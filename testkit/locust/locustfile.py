"""Load profile for SRS 8.1 and 8.3: merchants of the stand through the VIP.

API keys come from the stand-setup keys file (WEIGATE_KEYS_FILE, outside git).
Merchant (8.1) pays every created invoice through payer-sim (PAYER_SIM_URL, required: the run does not start
without it). payer-sim is not behind the gateway and is not reported to Locust: the calls stay out of the
Aggregated row (NFR-01 RPS, error share). Their result is counted here and printed at the end of the run.
The gateway CA is taken from WEIGATE_CA_FILE (PEM of ClusterIssuer weigate-ca; verification stays on): Locust sets
trust_env=False on its HttpSession, so REQUESTS_CA_BUNDLE is ignored. --host must be https://weigate.home.arpa
(the only SAN of the certificate), resolved to the VIP by a hosts entry.
Contracts: contracts/openapi/merchant-service.yaml, contracts/openapi/invoice-service.yaml.
"""
import json
import logging
import os
import random
import sys
import time
import uuid

import requests
from gevent.pool import Group
from locust import HttpUser, constant_throughput, events, task

# SRS 8.1: per merchant ~0.75 invoices/s and ~3 status requests/s: one request in five creates an invoice.
CREATE_PER_S = 0.75
POLL_PER_S = 3.0
# SRS 8.3: the extra merchant creates 3 invoices/s (limit 1/s) for 1 minute.
VIOLATOR_CREATE_PER_S = 3.0
VIOLATOR_SECONDS = 60
# The JWT lives 15 minutes. It is renewed after 13 minutes plus up to 60 s of jitter; first tokens are spread by
# the ramp-up (60 merchants in 3 minutes), so renewals stay far below the limit of 30 requests/min per IP.
TOKEN_RENEW_S = 13 * 60
TOKEN_JITTER_S = 60
KNOWN_INVOICES = 50

log = logging.getLogger("weigate.payer")
PAYER_TIMEOUT_S = 30

_keys = None
_pending = Group()   # background payer-sim calls, awaited at the end of the run
_payer = None   # requests.Session to payer-sim, created on the first payment
_pay = {"ok": 0, "failed": 0}
_taken = {"regular": 0, "extra": 0}


def _entries(extra):
    global _keys
    if _keys is None:
        with open(os.environ["WEIGATE_KEYS_FILE"], encoding="utf-8") as f:
            _keys = json.load(f)["merchants"]
    return [e for e in _keys if ("-extra-" in e["name"]) == extra]


def _take(kind):
    entries = _entries(kind == "extra")
    i = _taken[kind]
    if i >= len(entries):
        raise RuntimeError(f"not enough {kind} merchants in the keys file")
    _taken[kind] = i + 1
    return entries[i]


@events.init.add_listener
def _require_payer_sim(environment, **_):
    if any(issubclass(c, Merchant) for c in environment.user_classes) and not os.environ.get("PAYER_SIM_URL"):
        log.error("PAYER_SIM_URL is not set: 8.1 needs payments (kubectl -n apps port-forward svc/payer-sim "
                  "18080:8080, PAYER_SIM_URL=http://127.0.0.1:18080)")
        sys.exit(1)


@events.quitting.add_listener
def _report_payments(environment, **_):
    _pending.join(timeout=PAYER_TIMEOUT_S)
    if _pay["ok"] or _pay["failed"]:
        log.info("payer-sim: %d payments requested, %d failed", _pay["ok"], _pay["failed"])
    if _pay["failed"]:
        environment.process_exit_code = 1


def _pay_invoice(invoice_id):
    """POST /payments to payer-sim; payer-sim decides pay/underpay/skip by its own shares."""
    global _payer
    if _payer is None:
        _payer = requests.Session()
        _payer.mount("http://", requests.adapters.HTTPAdapter(pool_maxsize=200))
        _payer.mount("https://", requests.adapters.HTTPAdapter(pool_maxsize=200))
    try:
        r = _payer.post(os.environ["PAYER_SIM_URL"].rstrip("/") + "/payments", json={"invoiceId": invoice_id},
                        timeout=PAYER_TIMEOUT_S)
        ok = r.status_code == 200
        detail = r.status_code
    except requests.RequestException as e:
        ok, detail = False, type(e).__name__
    if ok:
        _pay["ok"] += 1
    else:
        _pay["failed"] += 1
        log.warning("payer-sim %s: %s", invoice_id, detail)


def _apply_ca(client):
    """Gateway session trusts the stand CA from WEIGATE_CA_FILE; without it the system trust store is used."""
    ca = os.environ.get("WEIGATE_CA_FILE")
    if ca:
        client.verify = ca


class _Merchant(HttpUser):
    abstract = True
    kind = "regular"
    pays = False

    def on_start(self):
        _apply_ca(self.client)
        self.entry = _take(self.kind)
        self.token = None
        self.renew_at = 0.0
        self.invoices = []
        self.seq = 0
        self.tick_no = 0

    def _auth(self):
        """Returns headers with a valid JWT, exchanging the API key when it is missing or about to expire."""
        while self.token is None or time.time() >= self.renew_at:
            with self.client.post("/api/v1/auth/token", json={"apiKey": self.entry["apiKey"]},
                                  name="token", catch_response=True) as r:
                if r.status_code == 200:
                    self.token = r.json()["accessToken"]
                    self.renew_at = time.time() + TOKEN_RENEW_S + random.uniform(0, TOKEN_JITTER_S)
                elif r.status_code == 429:
                    r.failure("429 on token")
                    time.sleep(float(r.headers.get("Retry-After", "5")))
                else:
                    r.failure(f"token {r.status_code}")
                    time.sleep(5)
        return {"Authorization": f"Bearer {self.token}"}

    def _create(self, name="create", ok_429=False):
        self.seq += 1
        body = {"amountUsdCents": random.randint(1000, 50000), "orderId": f"{self.entry['name']}-{self.seq}"}
        headers = {**self._auth(), "Idempotency-Key": str(uuid.uuid4())}
        with self.client.post("/api/v1/invoices", json=body, headers=headers, name=name, catch_response=True) as r:
            if r.status_code == 201:
                invoice_id = r.json()["invoiceId"]
                self.invoices.append(invoice_id)
                del self.invoices[:-KNOWN_INVOICES]
                if self.pays:
                    # in the background: the call must not slow down the merchant's request cycle
                    _pending.spawn(_pay_invoice, invoice_id)
            elif ok_429 and r.status_code == 429:
                if r.headers.get("Retry-After"):
                    r.success()
                else:
                    r.failure("429 without Retry-After")
            else:
                r.failure(f"create {r.status_code}")

    def _poll(self):
        invoice_id = random.choice(self.invoices)
        with self.client.get(f"/api/v1/invoices/{invoice_id}", headers=self._auth(),
                             name="status", catch_response=True) as r:
            if r.status_code != 200:
                r.failure(f"status {r.status_code}")


class Merchant(_Merchant):
    """SRS 8.1 merchant: a cycle of five requests, one invoice and four status polls."""
    pays = True
    wait_time = constant_throughput(CREATE_PER_S + POLL_PER_S)

    @task
    def tick(self):
        self.tick_no += 1
        if self.tick_no % 5 == 1 or not self.invoices:
            self._create()
        else:
            self._poll()


class Violator(_Merchant):
    """SRS 8.3 extra merchant: 3 invoices/s for one minute, 429 with Retry-After is the expected answer.
    Does not pay: 8.3 checks the limit, and its invoices would skew the 80/10/10 shares of 8.1."""
    kind = "extra"
    wait_time = constant_throughput(VIOLATOR_CREATE_PER_S)

    def on_start(self):
        super().on_start()
        self.stop_at = time.time() + VIOLATOR_SECONDS

    @task
    def tick(self):
        if time.time() >= self.stop_at:
            self.environment.runner.quit()
            return
        self._create(name="create (violator)", ok_429=True)

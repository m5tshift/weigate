package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/trace"
)

func headerValue(r *kgo.Record, key string) string {
	for _, h := range r.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func TestNewRecord(t *testing.T) {
	c := newTestCodec(t)
	ev := validEvent(t)
	rec, err := newRecord(ctxWithSpan(t), c, "invoice.events", ev)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Topic != "invoice.events" || string(rec.Key) != ev.Subject {
		t.Fatalf("topic/key: %s %s", rec.Topic, rec.Key)
	}
	if headerValue(rec, "content-type") != ContentType {
		t.Fatalf("content-type: %q", headerValue(rec, "content-type"))
	}
	if headerValue(rec, "traceparent") != "00-"+testTraceID+"-"+testSpanID+"-01" {
		t.Fatalf("traceparent: %q", headerValue(rec, "traceparent"))
	}
	if got, err := c.Decode(rec.Value); err != nil || got.ID != ev.ID {
		t.Fatalf("value: %v %v", got, err)
	}

	ev.Type = "invoice.paid"
	if _, err := newRecord(context.Background(), c, "t", ev); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("got %v", err)
	}
}

func TestProducerConstructorAndInvalidPublish(t *testing.T) {
	c := newTestCodec(t)
	if _, err := NewProducer(c, nil); !errors.Is(err, errNoBrokers) {
		t.Fatalf("got %v", err)
	}
	if _, err := NewProducer(c, []string{"x:1"}, kgo.ProduceRequestTimeout(0)); err == nil {
		t.Fatal("invalid franz-go option must fail")
	}
	p, err := NewProducer(c, []string{"127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ev := validEvent(t)
	ev.DataSchema = "unknown"
	if err := p.Publish(context.Background(), "t", ev); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("got %v", err)
	}
}

func TestConsumerConstructor(t *testing.T) {
	c := newTestCodec(t)
	b := []string{"127.0.0.1:1"}
	if _, err := NewConsumer(c, nil, nil, "g", []string{"t"}); !errors.Is(err, errNoBrokers) {
		t.Fatalf("got %v", err)
	}
	if _, err := NewConsumer(c, nil, b, "", []string{"t"}); err == nil {
		t.Fatal("empty group must fail")
	}
	if _, err := NewConsumer(c, nil, b, "g", nil); err == nil {
		t.Fatal("no topics must fail")
	}
	if _, err := NewConsumer(c, nil, b, "g", []string{"t"}, kgo.ProduceRequestTimeout(0)); err == nil {
		t.Fatal("invalid franz-go option must fail")
	}
}

func TestRunReturnsNilWhenStopped(t *testing.T) {
	c := newTestCodec(t)
	handler := func(context.Context, Event) error { t.Fatal("unexpected event"); return nil }

	cons, err := NewConsumer(c, nil, []string{"127.0.0.1:1"}, "g", []string{"t"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cons.Run(ctx, handler); err != nil {
		t.Fatalf("cancelled: %v", err)
	}
	cons.Close()
	if err := cons.Run(context.Background(), handler); err != nil {
		t.Fatalf("closed: %v", err)
	}
}

func testConsumer(t *testing.T) (*Consumer, *bytes.Buffer) {
	var buf bytes.Buffer
	return &Consumer{codec: newTestCodec(t), log: slog.New(slog.NewTextHandler(&buf, nil))}, &buf
}

func TestProcessDeliversEventWithRemoteTrace(t *testing.T) {
	cons, _ := testConsumer(t)
	rec, err := newRecord(ctxWithSpan(t), cons.codec, "invoice.events", validEvent(t))
	if err != nil {
		t.Fatal(err)
	}
	rec.Partition, rec.Offset = 2, 41
	var got Event
	var sc trace.SpanContext
	var pos Position
	err = cons.process(context.Background(), rec, func(ctx context.Context, ev Event) error {
		got, sc = ev, trace.SpanContextFromContext(ctx)
		pos, _ = PositionFrom(ctx)
		return nil
	})
	if err != nil || got.Type != "invoice.created" {
		t.Fatalf("event %+v, err %v", got, err)
	}
	if pos != (Position{Topic: "invoice.events", Partition: 2, Offset: 41}) {
		t.Fatalf("position %+v", pos)
	}
	if _, ok := PositionFrom(context.Background()); ok {
		t.Fatal("position without a record")
	}
	// Without an SDK the consumer span is non-recording and passes the remote context through.
	if sc.TraceID().String() != testTraceID {
		t.Fatalf("handler context lost the trace: %+v", sc)
	}
}

func TestProcessHandlerError(t *testing.T) {
	cons, _ := testConsumer(t)
	rec, err := newRecord(context.Background(), cons.codec, "t", validEvent(t))
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := cons.process(context.Background(), rec, func(context.Context, Event) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestProcessSkipsInvalidEvent(t *testing.T) {
	cons, buf := testConsumer(t)
	rec := &kgo.Record{Topic: "t", Value: []byte("garbage")}
	err := cons.process(context.Background(), rec, func(context.Context, Event) error { t.Fatal("handler called"); return nil })
	if err != nil {
		t.Fatalf("invalid event must be skipped, got %v", err)
	}
	if !strings.Contains(buf.String(), "skipping invalid event") {
		t.Fatalf("not logged: %s", buf.String())
	}
}

func TestHandleBatchStopsAtFirstError(t *testing.T) {
	cons, buf := testConsumer(t)
	mk := func(offset int64) *kgo.Record {
		rec, err := newRecord(context.Background(), cons.codec, "t", validEvent(t))
		if err != nil {
			t.Fatal(err)
		}
		rec.Offset = offset
		return rec
	}
	fetches := kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: "t", Partitions: []kgo.FetchPartition{
		{Partition: 0, Records: []*kgo.Record{mk(0), mk(1), mk(2)}},
	}}}}, {Topics: []kgo.FetchTopic{{Topic: "t", Partitions: []kgo.FetchPartition{
		{Partition: 1, Err: errors.New("fetch broke")},
	}}}}}
	boom := errors.New("boom")
	var seen int
	done, err := cons.handleBatch(context.Background(), fetches, func(context.Context, Event) error {
		seen++
		if seen == 2 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) || len(done) != 1 || done[0].Offset != 0 || seen != 2 {
		t.Fatalf("done=%d seen=%d err=%v", len(done), seen, err)
	}
	if !strings.Contains(buf.String(), "fetch broke") {
		t.Fatalf("fetch error not logged: %s", buf.String())
	}

	done, err = cons.handleBatch(context.Background(), fetches, func(context.Context, Event) error { return nil })
	if err != nil || len(done) != 3 {
		t.Fatalf("done=%d err=%v", len(done), err)
	}
}

func TestProcessBatch(t *testing.T) {
	cons, buf := testConsumer(t)
	traced, err := newRecord(ctxWithSpan(t), cons.codec, "invoice.events", validEvent(t))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := newRecord(context.Background(), cons.codec, "invoice.events", validEvent(t))
	if err != nil {
		t.Fatal(err)
	}
	invalid := &kgo.Record{Topic: "invoice.events", Value: []byte("garbage")}
	var got []Event
	err = cons.processBatch(context.Background(), []*kgo.Record{traced, invalid, plain}, func(_ context.Context, evs []Event) error {
		got = evs
		return nil
	})
	// The invalid event is logged and left out; the others come in order in one call.
	if err != nil || len(got) != 2 || !strings.Contains(buf.String(), "skipping invalid event") {
		t.Fatalf("events %d, err %v, log %s", len(got), err, buf.String())
	}
	calls := 0
	if err := cons.processBatch(context.Background(), []*kgo.Record{invalid}, func(context.Context, []Event) error {
		calls++
		return nil
	}); err != nil || calls != 0 {
		t.Fatalf("only invalid events: calls %d, err %v", calls, err)
	}
	boom := errors.New("boom")
	if err := cons.processBatch(context.Background(), []*kgo.Record{plain}, func(context.Context, []Event) error {
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	if err := cons.RunBatch(context.Background(), 0, nil); err == nil {
		t.Fatal("batch size 0 accepted")
	}
}

type fakeProducerClient struct {
	calls   int
	records []*kgo.Record
	failAt  map[int]error
}

func (f *fakeProducerClient) ProduceSync(_ context.Context, rs ...*kgo.Record) kgo.ProduceResults {
	f.calls++
	f.records = append(f.records, rs...)
	out := make(kgo.ProduceResults, len(rs))
	for i, r := range rs {
		out[i] = kgo.ProduceResult{Record: r, Err: f.failAt[i]}
	}
	return out
}

func (f *fakeProducerClient) Close() {}

func TestProducerPublishBatch(t *testing.T) {
	c := newTestCodec(t)
	fc := &fakeProducerClient{failAt: map[int]error{1: errors.New("broker timeout")}}
	p := &Producer{client: fc, codec: c}

	if errs := p.PublishBatch(context.Background(), nil); errs != nil || fc.calls != 0 {
		t.Fatalf("empty batch: errs=%v calls=%d", errs, fc.calls)
	}

	ev1, ev2, ev3 := validEvent(t), validEvent(t), validEvent(t)
	bad := validEvent(t)
	bad.DataSchema = "unknown"

	errs := p.PublishBatch(context.Background(), []Message{
		{Ctx: ctxWithSpan(t), Topic: "invoice.events", Event: ev1},
		{Topic: "invoice.events", Event: bad},
		{Topic: "invoice.events", Event: ev2},
		{Topic: "invoice.events", Event: ev3},
	})
	if fc.calls != 1 {
		t.Fatalf("ProduceSync calls = %d, want 1", fc.calls)
	}
	if len(fc.records) != 3 {
		t.Fatalf("sent records = %d, want 3", len(fc.records))
	}
	if len(errs) != 4 {
		t.Fatalf("errs len = %d, want 4", len(errs))
	}
	if errs[0] != nil {
		t.Fatalf("errs[0] = %v, want nil", errs[0])
	}
	if !errors.Is(errs[1], ErrInvalidEvent) {
		t.Fatalf("errs[1] = %v, want ErrInvalidEvent", errs[1])
	}
	// fc.failAt[1] corresponds to the 2nd valid record (msgs[2] = ev2).
	if errs[2] == nil || !strings.Contains(errs[2].Error(), "broker timeout") {
		t.Fatalf("errs[2] = %v, want broker timeout", errs[2])
	}
	if errs[3] != nil {
		t.Fatalf("errs[3] = %v, want nil", errs[3])
	}
	if headerValue(fc.records[0], "traceparent") != "00-"+testTraceID+"-"+testSpanID+"-01" {
		t.Fatalf("traceparent not propagated on batch record 0: %q", headerValue(fc.records[0], "traceparent"))
	}
}

type fakeConsumerClient struct {
	mu             sync.Mutex
	fetches        []kgo.Fetches
	idx            int
	committed      []*kgo.Record
	commitCalls    int
	commitErr      error
	allowCalls     int
	closeAllowCall int
}

func (f *fakeConsumerClient) nextFetch() kgo.Fetches {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.idx >= len(f.fetches) {
		return kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: "t", Partitions: []kgo.FetchPartition{{Err: kgo.ErrClientClosed}}}}}}
	}
	res := f.fetches[f.idx]
	f.idx++
	return res
}

func (f *fakeConsumerClient) PollFetches(context.Context) kgo.Fetches      { return f.nextFetch() }
func (f *fakeConsumerClient) PollRecords(context.Context, int) kgo.Fetches { return f.nextFetch() }
func (f *fakeConsumerClient) AllowRebalance()                              { f.mu.Lock(); f.allowCalls++; f.mu.Unlock() }
func (f *fakeConsumerClient) CloseAllowingRebalance()                      { f.mu.Lock(); f.closeAllowCall++; f.mu.Unlock() }
func (f *fakeConsumerClient) CommitRecords(_ context.Context, rs ...*kgo.Record) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commitCalls++
	f.committed = append(f.committed, rs...)
	return f.commitErr
}

func newFencedTestConsumer(t *testing.T, fc *fakeConsumerClient) (*Consumer, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	return &Consumer{
		client:         fc,
		codec:          newTestCodec(t),
		log:            slog.New(slog.NewTextHandler(&buf, nil)),
		trackOwnership: true,
		owned:          make(map[topicPartition]uint64),
	}, &buf
}

func TestConsumerAllowsRebalanceAndFencesRevokedPartitions(t *testing.T) {
	c := newTestCodec(t)
	mk := func(part int32, offset int64) *kgo.Record {
		rec, err := newRecord(context.Background(), c, "t", validEvent(t))
		if err != nil {
			t.Fatal(err)
		}
		rec.Partition, rec.Offset = part, offset
		return rec
	}

	// Case 1: Partition 0 stays owned, partition 1 is revoked mid-batch, partition 2 is revoked and reassigned.
	// Only partition 0's record must be committed; AllowRebalance must be called on every poll.
	fc := &fakeConsumerClient{fetches: []kgo.Fetches{
		{{Topics: []kgo.FetchTopic{{Topic: "t", Partitions: []kgo.FetchPartition{
			{Partition: 0, Records: []*kgo.Record{mk(0, 10)}},
			{Partition: 1, Records: []*kgo.Record{mk(1, 20)}},
			{Partition: 2, Records: []*kgo.Record{mk(2, 30)}},
		}}}}},
	}}
	cons, buf := newFencedTestConsumer(t, fc)
	cons.onAssigned(map[string][]int32{"t": {0, 1, 2}})

	err := cons.Run(context.Background(), func(ctx context.Context, _ Event) error {
		pos, _ := PositionFrom(ctx)
		if pos.Partition == 1 {
			cons.onRevoked(map[string][]int32{"t": {1, 2}})
			cons.onAssigned(map[string][]int32{"t": {2}}) // reassigned in a newer generation
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Run err: %v", err)
	}
	if fc.commitCalls != 1 || len(fc.committed) != 1 || fc.committed[0].Partition != 0 || fc.committed[0].Offset != 10 {
		t.Fatalf("committed = %+v (calls=%d), want only p0@10", fc.committed, fc.commitCalls)
	}
	// 2 polls: 1 data batch + 1 client-closed poll; AllowRebalance called for both.
	if fc.allowCalls != 2 {
		t.Fatalf("allowCalls = %d, want 2", fc.allowCalls)
	}
	if !strings.Contains(buf.String(), "skipping commit for revoked partition") {
		t.Fatalf("expected warning log, got: %s", buf.String())
	}

	// Case 2: All partitions revoked during RunBatch -> CommitRecords is NOT called at all.
	fc2 := &fakeConsumerClient{fetches: []kgo.Fetches{
		{{Topics: []kgo.FetchTopic{{Topic: "t", Partitions: []kgo.FetchPartition{
			{Partition: 0, Records: []*kgo.Record{mk(0, 5)}},
		}}}}},
	}}
	cons2, _ := newFencedTestConsumer(t, fc2)
	cons2.onAssigned(map[string][]int32{"t": {0}})
	err = cons2.RunBatch(context.Background(), 10, func(context.Context, []Event) error {
		cons2.onRevoked(map[string][]int32{"t": {0}})
		return nil
	})
	if err != nil {
		t.Fatalf("RunBatch err: %v", err)
	}
	if fc2.commitCalls != 0 {
		t.Fatalf("commitCalls = %d, want 0 when all partitions revoked", fc2.commitCalls)
	}
	if fc2.allowCalls != 2 {
		t.Fatalf("allowCalls = %d, want 2", fc2.allowCalls)
	}

	// Case 3: Handler error still calls AllowRebalance and commits nothing.
	boom := errors.New("boom")
	fc3 := &fakeConsumerClient{fetches: []kgo.Fetches{
		{{Topics: []kgo.FetchTopic{{Topic: "t", Partitions: []kgo.FetchPartition{
			{Partition: 0, Records: []*kgo.Record{mk(0, 1)}},
		}}}}},
	}}
	cons3, _ := newFencedTestConsumer(t, fc3)
	cons3.onAssigned(map[string][]int32{"t": {0}})
	if err := cons3.Run(context.Background(), func(context.Context, Event) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v, want boom", err)
	}
	if fc3.allowCalls != 1 || fc3.commitCalls != 0 {
		t.Fatalf("allowCalls=%d commitCalls=%d, want 1 and 0", fc3.allowCalls, fc3.commitCalls)
	}

	// Case 4: Close delegates to CloseAllowingRebalance.
	cons3.Close()
	if fc3.closeAllowCall != 1 {
		t.Fatalf("closeAllowCall = %d, want 1", fc3.closeAllowCall)
	}
}

func TestConsumerOwnershipConcurrent(t *testing.T) {
	cons, _ := newFencedTestConsumer(t, &fakeConsumerClient{})
	rec := &kgo.Record{Topic: "t", Partition: 0, Offset: 1}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			cons.onAssigned(map[string][]int32{"t": {0, 1}})
			cons.onRevoked(map[string][]int32{"t": {0}})
		}()
		go func() {
			defer wg.Done()
			snap := cons.snapshotOwned()
			_ = cons.filterOwned([]*kgo.Record{rec}, snap)
		}()
	}
	wg.Wait()
}

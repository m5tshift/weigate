package kafka

import (
	"context"
	"errors"
	"fmt"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/m5tshift/weigate/pkg/kafka"

type producerClient interface {
	ProduceSync(ctx context.Context, rs ...*kgo.Record) kgo.ProduceResults
	Close()
}

// Producer publishes events. The client is idempotent: franz-go enables idempotent writes with
// acks=all, so a retried batch does not create duplicates in the partition (SRS 4.1.5).
type Producer struct {
	client producerClient
	codec  *Codec
}

// Message is one event in a batch passed to Producer.PublishBatch.
type Message struct {
	// Ctx carries the trace context for this event; if nil, PublishBatch uses its ctx argument.
	Ctx   context.Context
	Topic string
	Event Event
}

// NewProducer connects to the brokers. opts are extra franz-go options (client id, TLS, ...).
func NewProducer(codec *Codec, brokers []string, opts ...kgo.Opt) (*Producer, error) {
	if len(brokers) == 0 {
		return nil, errNoBrokers
	}
	base := []kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.RecordPartitioner(kgo.UniformBytesPartitioner(64<<10, true, true, nil)),
	}
	cl, err := kgo.NewClient(append(base, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("kafka: producer: %w", err)
	}
	return &Producer{client: cl, codec: codec}, nil
}

// newRecord builds the Kafka record of an event: key = subject, value = envelope, headers =
// content type and the trace context of ctx.
func newRecord(ctx context.Context, codec *Codec, topic string, ev Event) (*kgo.Record, error) {
	val, err := codec.Encode(ev)
	if err != nil {
		return nil, err
	}
	rec := &kgo.Record{
		Topic:   topic,
		Key:     []byte(ev.Subject),
		Value:   val,
		Headers: []kgo.RecordHeader{{Key: "content-type", Value: []byte(ContentType)}},
	}
	InjectTrace(ctx, &rec.Headers)
	return rec, nil
}

// Publish validates the event and writes it to the topic, returning after the brokers acknowledged it.
// A producer span is started, so the trace continues in consumers.
func (p *Producer) Publish(ctx context.Context, topic string, ev Event) error {
	return p.PublishBatch(ctx, []Message{{Ctx: ctx, Topic: topic, Event: ev}})[0]
}

// PublishBatch validates and writes msgs to Kafka in a single ProduceSync round trip, preserving
// message order per partition. The returned slice has the same length as msgs; entry i is nil when
// msgs[i] was acknowledged by the brokers and non-nil on encode or broker failure.
func (p *Producer) PublishBatch(ctx context.Context, msgs []Message) []error {
	if len(msgs) == 0 {
		return nil
	}
	errs := make([]error, len(msgs))
	recs := make([]*kgo.Record, 0, len(msgs))
	idx := make([]int, 0, len(msgs))
	spans := make([]trace.Span, len(msgs))
	defer func() {
		for _, sp := range spans {
			if sp != nil {
				sp.End()
			}
		}
	}()

	tracer := otel.Tracer(tracerName)
	for i, m := range msgs {
		mctx := m.Ctx
		if mctx == nil {
			mctx = ctx
		}
		sctx, span := tracer.Start(mctx, m.Topic+" publish",
			trace.WithSpanKind(trace.SpanKindProducer),
			trace.WithAttributes(
				attribute.String("messaging.system", "kafka"),
				attribute.String("messaging.destination.name", m.Topic),
				attribute.String("messaging.operation.type", "publish"),
				attribute.String("cloudevents.type", m.Event.Type),
				attribute.String("cloudevents.id", m.Event.ID)))
		spans[i] = span

		rec, err := newRecord(sctx, p.codec, m.Topic, m.Event)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "publish failed")
			errs[i] = fmt.Errorf("kafka: publish %s to %s: %w", m.Event.Type, m.Topic, err)
			continue
		}
		recs = append(recs, rec)
		idx = append(idx, i)
	}
	if len(recs) == 0 {
		return errs
	}
	for k, res := range p.client.ProduceSync(ctx, recs...) {
		if res.Err != nil {
			i := idx[k]
			spans[i].RecordError(res.Err)
			spans[i].SetStatus(codes.Error, "publish failed")
			errs[i] = fmt.Errorf("kafka: publish %s to %s: %w", msgs[i].Event.Type, msgs[i].Topic, res.Err)
		}
	}
	return errs
}

// Close flushes buffered records and closes the client.
func (p *Producer) Close() { p.client.Close() }

var errNoBrokers = errors.New("kafka: no brokers")

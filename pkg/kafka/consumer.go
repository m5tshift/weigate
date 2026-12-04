package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type consumerClient interface {
	PollFetches(ctx context.Context) kgo.Fetches
	PollRecords(ctx context.Context, maxPollRecords int) kgo.Fetches
	CommitRecords(ctx context.Context, rs ...*kgo.Record) error
	AllowRebalance()
	CloseAllowingRebalance()
}

type topicPartition struct {
	topic     string
	partition int32
}

// Handler processes one event. ctx carries the remote trace context of the producer. A returned error
// stops the consumer without committing the event, so it is delivered again after a restart.
type Handler func(ctx context.Context, ev Event) error

// Consumer is a consumer group member with manual offset commits: an offset is committed only after
// the handler returned nil, so delivery is at-least-once. Handlers must be idempotent (see Deduper).
// Rebalances are blocked between poll and commit and partition ownership is fenced across revocations,
// so a slow member cannot commit stale offsets after losing a partition.
type Consumer struct {
	client consumerClient
	codec  *Codec
	log    *slog.Logger

	mu             sync.Mutex
	trackOwnership bool
	gen            uint64
	owned          map[topicPartition]uint64
}

// NewConsumer joins the group and subscribes to topics. Without a committed offset the group starts
// from the oldest record. opts are extra franz-go options.
func NewConsumer(codec *Codec, log *slog.Logger, brokers []string, group string, topics []string, opts ...kgo.Opt) (*Consumer, error) {
	if len(brokers) == 0 {
		return nil, errNoBrokers
	}
	if group == "" || len(topics) == 0 {
		return nil, errors.New("kafka: consumer needs a group and topics")
	}
	if log == nil {
		log = slog.Default()
	}
	c := &Consumer{
		codec:          codec,
		log:            log,
		trackOwnership: true,
		owned:          make(map[topicPartition]uint64),
	}
	base := []kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topics...),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsAssigned(func(_ context.Context, _ *kgo.Client, assigned map[string][]int32) {
			c.onAssigned(assigned)
		}),
		kgo.OnPartitionsRevoked(func(_ context.Context, _ *kgo.Client, revoked map[string][]int32) {
			c.onRevoked(revoked)
		}),
		kgo.OnPartitionsLost(func(_ context.Context, _ *kgo.Client, lost map[string][]int32) {
			c.onRevoked(lost)
		}),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.FetchIsolationLevel(kgo.ReadCommitted()),
	}
	cl, err := kgo.NewClient(append(base, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("kafka: consumer: %w", err)
	}
	c.client = cl
	return c, nil
}

func (c *Consumer) onAssigned(assigned map[string][]int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for topic, parts := range assigned {
		for _, p := range parts {
			c.owned[topicPartition{topic: topic, partition: p}] = c.gen
		}
	}
}

func (c *Consumer) onRevoked(revoked map[string][]int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for topic, parts := range revoked {
		for _, p := range parts {
			delete(c.owned, topicPartition{topic: topic, partition: p})
		}
	}
}

func (c *Consumer) snapshotOwned() map[topicPartition]uint64 {
	if !c.trackOwnership {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.owned)
}

func (c *Consumer) filterOwned(recs []*kgo.Record, snap map[topicPartition]uint64) []*kgo.Record {
	if !c.trackOwnership || len(recs) == 0 {
		return recs
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*kgo.Record, 0, len(recs))
	var skipped map[topicPartition]struct{}
	for _, rec := range recs {
		tp := topicPartition{topic: rec.Topic, partition: rec.Partition}
		snapGen, okSnap := snap[tp]
		curGen, okCur := c.owned[tp]
		if okSnap && okCur && snapGen == curGen {
			out = append(out, rec)
			continue
		}
		if skipped == nil {
			skipped = make(map[topicPartition]struct{})
		}
		if _, logged := skipped[tp]; !logged {
			skipped[tp] = struct{}{}
			c.log.Warn("kafka: skipping commit for revoked partition", "topic", rec.Topic, "partition", rec.Partition)
		}
	}
	return out
}

// Run polls and handles records until ctx is cancelled (returns nil), the client is closed (nil)
// or a handler fails (returns its error). Records are handled in order per partition, and each
// batch is committed after all of its records were handled.
func (c *Consumer) Run(ctx context.Context, h Handler) error {
	for {
		stop, err := c.runOnce(ctx, h)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}

func (c *Consumer) runOnce(ctx context.Context, h Handler) (bool, error) {
	fetches := c.client.PollFetches(ctx)
	defer c.client.AllowRebalance()
	if fetches.IsClientClosed() || ctx.Err() != nil {
		return true, nil
	}
	snap := c.snapshotOwned()
	done, herr := c.handleBatch(ctx, fetches, h)
	if toCommit := c.filterOwned(done, snap); len(toCommit) > 0 {
		if err := c.client.CommitRecords(context.WithoutCancel(ctx), toCommit...); err != nil {
			return false, fmt.Errorf("kafka: commit: %w", err)
		}
	}
	return false, herr
}

// handleBatch handles the fetched records partition by partition, in order, and stops at the first
// handler error. It returns the records that were handled, which are safe to commit.
func (c *Consumer) handleBatch(ctx context.Context, fetches kgo.Fetches, h Handler) ([]*kgo.Record, error) {
	for _, fe := range fetches.Errors() {
		c.log.Warn("kafka fetch error", "topic", fe.Topic, "partition", fe.Partition, "error", fe.Err)
	}
	var done []*kgo.Record
	var herr error
	fetches.EachPartition(func(p kgo.FetchTopicPartition) {
		for _, rec := range p.Records {
			if herr != nil {
				return
			}
			if herr = c.process(ctx, rec, h); herr == nil {
				done = append(done, rec)
			}
		}
	})
	return done, herr
}

// process decodes one record and calls the handler under a consumer span linked to the producer's
// trace. A record that is not a valid event can never succeed, so it is logged and skipped (nil):
// retrying it would block the partition forever.
func (c *Consumer) process(ctx context.Context, rec *kgo.Record, h Handler) error {
	ctx = ExtractTrace(ctx, rec.Headers)
	ctx, span := otel.Tracer(tracerName).Start(ctx, rec.Topic+" process",
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", rec.Topic),
			attribute.String("messaging.operation.type", "process"),
			attribute.Int("messaging.destination.partition.id", int(rec.Partition)),
			attribute.Int64("messaging.kafka.offset", rec.Offset)))
	defer span.End()

	ev, err := c.codec.Decode(rec.Value)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid event")
		c.log.ErrorContext(ctx, "kafka: skipping invalid event",
			"topic", rec.Topic, "partition", rec.Partition, "offset", rec.Offset, "error", err)
		return nil
	}
	span.SetAttributes(attribute.String("cloudevents.type", ev.Type), attribute.String("cloudevents.id", ev.ID))
	ctx = WithPosition(ctx, Position{Topic: rec.Topic, Partition: rec.Partition, Offset: rec.Offset})
	if err := h(ctx, ev); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "handler failed")
		return fmt.Errorf("kafka: handle %s %s: %w", ev.Type, ev.ID, err)
	}
	return nil
}

// BatchHandler processes the events of one poll at once, in order within each partition. ctx carries the
// consumer span of the batch, linked to the producer's trace of every event. A returned error stops the consumer
// without committing any event of the batch, so the whole batch is delivered again: the writes must be idempotent.
type BatchHandler func(ctx context.Context, evs []Event) error

// RunBatch is Run for a handler that writes a poll of up to max records in one round trip instead of one per
// event (a projection in a remote store). Every poll is handled by one call and committed after it returned nil.
func (c *Consumer) RunBatch(ctx context.Context, maxRecords int, h BatchHandler) error {
	if maxRecords < 1 {
		return errors.New("kafka: batch size must be positive")
	}
	for {
		stop, err := c.runBatchOnce(ctx, maxRecords, h)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}

func (c *Consumer) runBatchOnce(ctx context.Context, maxRecords int, h BatchHandler) (bool, error) {
	fetches := c.client.PollRecords(ctx, maxRecords)
	defer c.client.AllowRebalance()
	if fetches.IsClientClosed() || ctx.Err() != nil {
		return true, nil
	}
	for _, fe := range fetches.Errors() {
		c.log.Warn("kafka fetch error", "topic", fe.Topic, "partition", fe.Partition, "error", fe.Err)
	}
	recs := fetches.Records()
	if len(recs) == 0 {
		return false, nil
	}
	snap := c.snapshotOwned()
	if err := c.processBatch(ctx, recs, h); err != nil {
		return false, err
	}
	if toCommit := c.filterOwned(recs, snap); len(toCommit) > 0 {
		if err := c.client.CommitRecords(context.WithoutCancel(ctx), toCommit...); err != nil {
			return false, fmt.Errorf("kafka: commit: %w", err)
		}
	}
	return false, nil
}

// processBatch decodes the records and calls the handler once under a consumer span linked to the producers'
// traces. Invalid events are logged and left out, as in process.
func (c *Consumer) processBatch(ctx context.Context, recs []*kgo.Record, h BatchHandler) error {
	links := make([]trace.Link, 0, len(recs))
	evs := make([]Event, 0, len(recs))
	for _, rec := range recs {
		if sc := trace.SpanContextFromContext(ExtractTrace(ctx, rec.Headers)); sc.IsValid() {
			links = append(links, trace.Link{SpanContext: sc})
		}
		ev, err := c.codec.Decode(rec.Value)
		if err != nil {
			c.log.ErrorContext(ctx, "kafka: skipping invalid event",
				"topic", rec.Topic, "partition", rec.Partition, "offset", rec.Offset, "error", err)
			continue
		}
		evs = append(evs, ev)
	}
	ctx, span := otel.Tracer(tracerName).Start(ctx, recs[0].Topic+" process",
		trace.WithSpanKind(trace.SpanKindConsumer), trace.WithLinks(links...),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", recs[0].Topic),
			attribute.String("messaging.operation.type", "process"),
			attribute.Int("messaging.batch.message_count", len(recs))))
	defer span.End()
	if len(evs) == 0 {
		return nil
	}
	if err := h(ctx, evs); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "handler failed")
		return fmt.Errorf("kafka: handle a batch of %d events: %w", len(evs), err)
	}
	return nil
}

// Position is the place of the record being handled in its topic.
type Position struct {
	Topic     string
	Partition int32
	Offset    int64
}

type positionKey struct{}

// PositionFrom returns the position of the record a Handler of Consumer is called for. A handler that
// keeps its own exactly-once state in a database (an ordered single-partition topic) stores the offset
// in the same transaction and skips records at or below it.
func PositionFrom(ctx context.Context) (Position, bool) {
	p, ok := ctx.Value(positionKey{}).(Position)
	return p, ok
}

// WithPosition returns ctx carrying p, as Consumer passes it to a Handler (tests of handlers).
func WithPosition(ctx context.Context, p Position) context.Context {
	return context.WithValue(ctx, positionKey{}, p)
}

// Close leaves the group and closes the client, unblocking any pending rebalance.
func (c *Consumer) Close() { c.client.CloseAllowingRebalance() }

package worker

import (
	"context"
	"fmt"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
	"github.com/twmb/franz-go/pkg/kgo"
)

// KafkaPublisher publishes transactional outbox events to a Kafka/Redpanda topic.
type KafkaPublisher struct {
	client *kgo.Client
	topic  string
}

// NewKafkaPublisher connects a pure-Go franz-go Kafka client and verifies broker reachability.
func NewKafkaPublisher(ctx context.Context, brokers []string, topic string) (*KafkaPublisher, error) {
	if len(brokers) == 0 {
		return nil, fmt.Errorf("no kafka brokers configured")
	}
	if topic == "" {
		topic = "flashsale.events"
	}

	cl, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.AllowAutoTopicCreation(),
		kgo.ProducerBatchCompression(kgo.SnappyCompression()),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka client: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := cl.Ping(pingCtx); err != nil {
		cl.Close()
		return nil, fmt.Errorf("ping kafka brokers %v: %w", brokers, err)
	}

	return &KafkaPublisher{
		client: cl,
		topic:  topic,
	}, nil
}

// Publish synchronously delivers one outbox event to Kafka partitioned by AggregateID.
func (p *KafkaPublisher) Publish(ctx context.Context, evt domain.OutboxEvent) error {
	rec := &kgo.Record{
		Topic: p.topic,
		Key:   []byte(evt.AggregateID),
		Value: evt.Payload,
		Headers: []kgo.RecordHeader{
			{Key: "event_id", Value: []byte(evt.ID)},
			{Key: "event_type", Value: []byte(evt.EventType)},
			{Key: "aggregate_type", Value: []byte(evt.AggregateType)},
		},
	}
	return p.client.ProduceSync(ctx, rec).FirstErr()
}

// Close flushes and closes the underlying Kafka client.
func (p *KafkaPublisher) Close() {
	if p.client != nil {
		p.client.Close()
	}
}

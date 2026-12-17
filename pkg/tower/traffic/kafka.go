package traffic

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

// DefaultKafkaTopic is the topic traffic events go to when none is configured.
const DefaultKafkaTopic = "mole-relay-traffic"

// KafkaOptions configures the Kafka sink.
type KafkaOptions struct {
	Brokers []string
	Topic   string
	TLS     bool
	// SASLMechanism is "", "plain", "scram-sha-256" or "scram-sha-512".
	SASLMechanism string
	Username      string
	Password      string
}

// Kafka streams every event to a topic as one JSON message, keyed by session so a
// session's events stay in order within a partition. ClickHouse consumes the topic
// (see ClickHouseDDL); the tower keeps nothing.
type Kafka struct {
	client *kgo.Client
	topic  string
}

// kafkaEvent is the wire form of an Event. Times are Unix milliseconds, which
// ClickHouse reads into DateTime64 the same way across versions and settings.
type kafkaEvent struct {
	ServerID         string `json:"server_id"`
	SessionID        string `json:"session_id"`
	TunnelID         string `json:"tunnel_id"`
	Leg              string `json:"leg"`
	Path             string `json:"path"`
	Rating           string `json:"rating"`
	ExporterClientID string `json:"exporter_client_id"`
	OwnerID          string `json:"owner_id"`
	ConsumerID       string `json:"consumer_id"`
	ConsumerRole     string `json:"consumer_role"`
	ConsumerOwnerID  string `json:"consumer_owner_id"`
	Attributed       uint8  `json:"attributed"`
	BytesUp          uint64 `json:"bytes_up"`
	BytesDown        uint64 `json:"bytes_down"`
	StreamsOpened    uint32 `json:"streams_opened"`
	StreamsClosed    uint32 `json:"streams_closed"`
	SrcIP            string `json:"src_ip"`
	SrcPort          uint16 `json:"src_port"`
	DstIP            string `json:"dst_ip"`
	DstPort          uint16 `json:"dst_port"`
	Protocol         string `json:"protocol"`
	StreamsDenied    uint32 `json:"streams_denied"`
	DenyReason       string `json:"deny_reason"`
	WindowStartMs    int64  `json:"window_start_ms"`
	WindowEndMs      int64  `json:"window_end_ms"`
}

// NewKafka connects a producer. It does not wait for the brokers to answer; the first
// write that cannot reach them fails and is retried by the pipeline.
func NewKafka(opts KafkaOptions) (*Kafka, error) {
	if len(opts.Brokers) == 0 {
		return nil, errors.New("traffic: the kafka backend needs at least one broker")
	}
	topic := opts.Topic
	if topic == "" {
		topic = DefaultKafkaTopic
	}
	kopts := []kgo.Opt{
		kgo.SeedBrokers(opts.Brokers...),
		kgo.DefaultProduceTopic(topic),
		// The first write creates the topic, so a deployment does not have to.
		kgo.AllowAutoTopicCreation(),
		kgo.ProducerBatchCompression(kgo.ZstdCompression(), kgo.Lz4Compression(), kgo.NoCompression()),
	}
	if opts.TLS {
		kopts = append(kopts, kgo.DialTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}))
	}
	mech, err := saslMechanism(opts)
	if err != nil {
		return nil, err
	}
	if mech != nil {
		kopts = append(kopts, kgo.SASL(mech))
	}
	client, err := kgo.NewClient(kopts...)
	if err != nil {
		return nil, fmt.Errorf("traffic: kafka client: %w", err)
	}
	return &Kafka{client: client, topic: topic}, nil
}

func saslMechanism(opts KafkaOptions) (sasl.Mechanism, error) {
	switch strings.ToLower(opts.SASLMechanism) {
	case "":
		return nil, nil
	case "plain":
		return plain.Auth{User: opts.Username, Pass: opts.Password}.AsMechanism(), nil
	case "scram-sha-256":
		return scram.Auth{User: opts.Username, Pass: opts.Password}.AsSha256Mechanism(), nil
	case "scram-sha-512":
		return scram.Auth{User: opts.Username, Pass: opts.Password}.AsSha512Mechanism(), nil
	default:
		return nil, fmt.Errorf("traffic: unknown kafka SASL mechanism %q: use plain, scram-sha-256 or scram-sha-512",
			opts.SASLMechanism)
	}
}

// Write produces the batch and waits until every record is acknowledged.
func (k *Kafka) Write(ctx context.Context, events []Event) error {
	records := make([]*kgo.Record, 0, len(events))
	for _, e := range events {
		attributed := uint8(0)
		if e.Attributed {
			attributed = 1
		}
		value, err := json.Marshal(kafkaEvent{
			ServerID:         e.ServerID,
			SessionID:        e.SessionID,
			TunnelID:         e.TunnelID,
			Leg:              string(e.Leg),
			Path:             e.Path,
			Rating:           e.Rating,
			ExporterClientID: e.ExporterClientID,
			OwnerID:          e.OwnerID,
			ConsumerID:       e.ConsumerID,
			ConsumerRole:     e.ConsumerRole,
			ConsumerOwnerID:  e.ConsumerOwnerID,
			Attributed:       attributed,
			BytesUp:          e.BytesUp,
			BytesDown:        e.BytesDown,
			StreamsOpened:    e.StreamsOpened,
			StreamsClosed:    e.StreamsClosed,
			SrcIP:            e.SrcIP,
			SrcPort:          e.SrcPort,
			DstIP:            e.DstIP,
			DstPort:          e.DstPort,
			Protocol:         e.Protocol,
			StreamsDenied:    e.StreamsDenied,
			DenyReason:       e.DenyReason,
			WindowStartMs:    e.WindowStart.UnixMilli(),
			WindowEndMs:      e.WindowEnd.UnixMilli(),
		})
		if err != nil {
			return err
		}
		records = append(records, &kgo.Record{Key: []byte(e.SessionID), Value: value})
	}
	return k.client.ProduceSync(ctx, records...).FirstErr()
}

// Close flushes and disconnects the producer.
func (k *Kafka) Close() error {
	k.client.Close()
	return nil
}

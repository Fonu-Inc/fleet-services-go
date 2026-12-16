// Command cornering finds harsh cornering from GPS fixes and road geometry, off the ingest path.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/truckmoov/services-go/internal/cornering"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/ids"
	"github.com/truckmoov/services-go/pkg/logger"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load("CORNERING", "3005")
	log := logger.New("cornering")
	slog.SetDefault(log)

	workerCfg, err := loadWorkerConfig(cfg)
	if err != nil {
		log.Error("cornering_config_invalid", "error", err.Error())
		os.Exit(1)
	}

	bus, err := eventbus.New(ctx, cfg.NATSURL, cfg.NATSStream, eventbus.Credentials{User: cfg.NATSUser, Password: cfg.NATSPassword}, log,
		eventbus.WithSigningSecret(cfg.EventSigningSecret))
	if err != nil {
		log.Error("eventbus_init_failed", "error", err.Error())
		os.Exit(1)
	}
	defer func() { _ = bus.Close() }()
	streamer, ok := bus.(eventbus.JetStreamer)
	if !ok {
		log.Error("eventbus_no_jetstream")
		os.Exit(1)
	}

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	metrics := cornering.NewMetrics(registry)
	client := valhalla.NewClient(cfg.ValhallaURL, &http.Client{Timeout: workerCfg.RequestTimeout})
	worker, err := cornering.NewWorker(workerCfg, client, bus, metrics, log, func() string { return ids.New("evt") })
	if err != nil {
		log.Error("cornering_worker_invalid", "error", err.Error())
		os.Exit(1)
	}

	go worker.Run(ctx)
	go func() {
		consumerCfg := cornering.ConsumerConfig{
			Stream:    cfg.NATSStream,
			Durable:   cornering.DurableName(workerCfg.Partition),
			BatchSize: envInt("CORNERING_FETCH_BATCH", 512),
			Decoders:  envInt("CORNERING_DECODERS", 4),
		}
		if err := cornering.Consume(ctx, streamer.JetStream(), consumerCfg, worker, log); err != nil {
			log.Error("cornering_consumer_failed", "error", err.Error())
			stop()
		}
	}()
	log.Info("cornering_started", "partition", workerCfg.Partition, "partitions", workerCfg.Partitions,
		"valhalla", cfg.ValhallaURL, "concurrency", workerCfg.Concurrency, "queue", workerCfg.QueueSize)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.Handle("/ready", httpx.ReadinessHandler("cornering", httpx.ReadinessCheck{Name: "nats", Probe: bus.Ping}))
	mux.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	if err := httpx.Run(ctx, ":"+cfg.Port, mux, log); err != nil {
		log.Error("service_stopped", "error", err.Error())
		os.Exit(1)
	}
}

func loadWorkerConfig(cfg config.Config) (cornering.Config, error) {
	partitions := envInt("CORNERING_PARTITIONS", 1)
	partition, err := partitionIndex(os.Getenv("CORNERING_PARTITION"), os.Getenv("POD_NAME"))
	if err != nil {
		return cornering.Config{}, err
	}
	return cornering.Config{
		Partitions: partitions,
		Partition:  partition,
		Shards:     envInt("CORNERING_SHARDS", 8),
		ShardQueue: envInt("CORNERING_SHARD_QUEUE", 1024),
		Trigger: cornering.TriggerConfig{
			WindowSize:    envInt("CORNERING_WINDOW_FIXES", 8),
			MinTurnDeg:    envFloat("CORNERING_TRIGGER_TURN_DEG", 25),
			MinSpeedKPH:   envFloat("CORNERING_TRIGGER_MIN_SPEED_KPH", 15),
			MaxExtensions: envInt("CORNERING_MAX_TURN_EXTENSIONS", 3),
			MaxGap:        envDuration("CORNERING_MAX_GAP", 30*time.Second),
		},
		Detect: cornering.DetectConfig{
			MinLateralG:          envFloat("CORNERING_MIN_LATERAL_G", 0.3),
			MinConfidence:        envFloat("CORNERING_MIN_CONFIDENCE", 0.4),
			JunctionTightRadiusM: envFloat("CORNERING_JUNCTION_TIGHT_RADIUS_M", 12),
			JunctionRadiusM:      envFloat("CORNERING_JUNCTION_RADIUS_M", 20),
			MinCurveRadiusM:      envFloat("CORNERING_MIN_CURVE_RADIUS_M", 8),
			MinArcM:              envFloat("CORNERING_MIN_ARC_M", 15),
			MinRoadTurnDeg:       envFloat("CORNERING_MIN_ROAD_TURN_DEG", 20),
		},
		MaxFixAge:        envDuration("CORNERING_MAX_FIX_AGE", 2*time.Minute),
		MaxAccuracyM:     envFloat("CORNERING_MAX_ACCURACY_M", 50),
		IdleEvict:        envDuration("CORNERING_IDLE_EVICT", 10*time.Minute),
		QueueSize:        envInt("CORNERING_QUEUE_SIZE", 256),
		Concurrency:      envInt("CORNERING_VALHALLA_CONCURRENCY", 8),
		RequestTimeout:   envDuration("CORNERING_VALHALLA_TIMEOUT", 2*time.Second),
		SigningSecret:    cfg.EventSigningSecret,
		AcceptUnsigned:   cfg.EventAcceptUnsigned,
		VerifySignatures: true,
	}, nil
}

// partitionIndex takes an explicit index, else the StatefulSet ordinal at the end of the pod name.
func partitionIndex(explicit, podName string) (int, error) {
	if explicit = strings.TrimSpace(explicit); explicit != "" {
		return strconv.Atoi(explicit)
	}
	if podName == "" {
		return 0, nil
	}
	i := strings.LastIndex(podName, "-")
	if i < 0 {
		return 0, fmt.Errorf("set CORNERING_PARTITION or a StatefulSet POD_NAME, got %q", podName)
	}
	return strconv.Atoi(podName[i+1:])
}

func envInt(key string, fallback int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil {
		return v
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(key)), 64); err == nil {
		return v
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key))); err == nil {
		return v
	}
	return fallback
}

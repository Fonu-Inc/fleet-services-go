package cornering

import "github.com/prometheus/client_golang/prometheus"

type Metrics struct {
	fixes        *prometheus.CounterVec
	triggers     prometheus.Counter
	dropped      *prometheus.CounterVec
	requests     *prometheus.CounterVec
	latency      prometheus.Histogram
	outcomes     *prometheus.CounterVec
	detections   *prometheus.CounterVec
	publishFails prometheus.Counter
	endToEnd     prometheus.Histogram
	queueDepth   prometheus.Gauge
	vehicles     prometheus.Gauge
}

func NewMetrics(registry prometheus.Registerer) *Metrics {
	m := &Metrics{
		fixes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cornering_fixes_total",
			Help: "Location events read, by what happened to them.",
		}, []string{"result"}),
		triggers: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cornering_turns_total",
			Help: "Candidate turns found from GPS course changes.",
		}),
		dropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cornering_turns_dropped_total",
			Help: "Candidate turns never sent to Valhalla because the worker was behind.",
		}, []string{"reason"}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cornering_valhalla_requests_total",
			Help: "Valhalla trace_attributes calls, by result.",
		}, []string{"result"}),
		latency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "cornering_valhalla_seconds",
			Help:    "Valhalla trace_attributes latency.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2, 5},
		}),
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cornering_evaluations_total",
			Help: "Matched turns, by outcome.",
		}, []string{"outcome"}),
		detections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cornering_detections_total",
			Help: "Harsh-cornering detections published, by method.",
		}, []string{"method"}),
		publishFails: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cornering_publish_failures_total",
			Help: "Detections that could not be published.",
		}),
		endToEnd: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "cornering_detection_delay_seconds",
			Help:    "From reading the fix that triggered a turn to publishing its detection.",
			Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2, 5, 10},
		}),
		queueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "cornering_queue_depth",
			Help: "Turns waiting for a Valhalla slot.",
		}),
		vehicles: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "cornering_vehicles",
			Help: "Vehicles with a window held in this worker.",
		}),
	}
	registry.MustRegister(m.fixes, m.triggers, m.dropped, m.requests, m.latency, m.outcomes,
		m.detections, m.publishFails, m.endToEnd, m.queueDepth, m.vehicles)
	return m
}

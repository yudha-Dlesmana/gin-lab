package health

type HealthReport struct {
	Status string         `json:"status"`
	Health []HealthResult `json:"health,omitempty"`
}

type HealthResult struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

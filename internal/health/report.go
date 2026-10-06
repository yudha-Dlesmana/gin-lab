package health

type Report struct {
	Status string   `json:"status"`
	Checks []Result `json:"checks,omitempty"`
}

type Result struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	LatencyMs int64  `json:"latency_ms"`
	Optional  bool   `json:"optional,omitempty"`
}

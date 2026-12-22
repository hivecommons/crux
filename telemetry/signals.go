package telemetry

import "strings"

// signalsEnabled reports which signals the environment asks crux to export:
// a signal is on when the shared or its signal-specific endpoint is set, the
// SDK is not disabled, and its OTEL_*_EXPORTER is not "none".
func signalsEnabled(getenv func(string) string) (traces, metrics, logs bool) {
	if strings.EqualFold(strings.TrimSpace(getenv(envSDKDisabled)), "true") {
		return false, false, false
	}
	shared := strings.TrimSpace(getenv(envEndpoint)) != ""
	traces = (shared || strings.TrimSpace(getenv(envTracesEndpoint)) != "") && !exporterNone(getenv(envTracesExporter))
	metrics = (shared || strings.TrimSpace(getenv(envMetricsEndpoint)) != "") && !exporterNone(getenv(envMetricsExporter))
	logs = (shared || strings.TrimSpace(getenv(envLogsEndpoint)) != "") && !exporterNone(getenv(envLogsExporter))
	return traces, metrics, logs
}

func exporterNone(v string) bool {
	return strings.EqualFold(strings.TrimSpace(v), "none")
}

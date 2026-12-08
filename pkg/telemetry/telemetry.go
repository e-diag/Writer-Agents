package telemetry

import "log/slog"

func Init(endpoint, service string) {
	if endpoint == "" {
		slog.Debug("telemetry disabled", "service", service)
		return
	}
	slog.Info("telemetry configured", "endpoint", endpoint, "service", service)
}

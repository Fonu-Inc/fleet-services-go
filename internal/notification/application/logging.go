package application

import "log/slog"

func warnOnError(event string, err error, attrs ...any) {
	if err != nil {
		slog.Default().Warn(event, append(attrs, "error", err)...)
	}
}

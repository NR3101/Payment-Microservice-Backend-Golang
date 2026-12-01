package logging

import (
	"io"
	"log/slog"
)

/*
	This file contains a simple logging package that provides a structured logger using the slog package. It defines an Options struct to configure the logger with service name, version, log level, and format (JSON or text). The New function creates a new slog.Logger instance based on the provided options. The shortTime function customizes the time format for log entries, and the ParseLevel function parses a string representation of a log level into a slog.Level type.
*/

type Options struct {
	Service string
	Version string
	Level   slog.Level
	Format  string
}

func New(w io.Writer, o Options) *slog.Logger {
	opts := &slog.HandlerOptions{Level: o.Level}
	var h slog.Handler
	switch o.Format {
	case "json":
		h = slog.NewJSONHandler(w, opts)
	default:
		opts.ReplaceAttr = shortTime
		h = slog.NewTextHandler(w, opts)
	}

	return slog.New(contextHandler{h}).With(
		slog.String("service", o.Service),
		slog.String("version", o.Version),
	)
}

func shortTime(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && len(groups) == 0 {
		a.Value = slog.StringValue(a.Value.Time().Format("15:04:05.000"))
	}
	return a
}

func ParseLevel(level string) (slog.Level, error) {
	var l slog.Level
	err := l.UnmarshalText([]byte(level))
	return l, err
}

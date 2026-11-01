package logger_test

import (
	"testing"

	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestInitLogger(t *testing.T) {
	tests := []struct {
		name      string
		env       string
		wantDebug bool
	}{
		{name: "production hides debug logs", env: "production"},
		{name: "anything else shows them", env: "development", wantDebug: true},
		{name: "an empty environment shows them", env: "", wantDebug: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(func() { logger.Log = nil })
			log := logger.InitLogger(tt.env)
			if log == nil || logger.Log != log {
				t.Fatalf("InitLogger returned %v, Log = %v", log, logger.Log)
			}
			if got := log.Core().Enabled(zapcore.DebugLevel); got != tt.wantDebug {
				t.Errorf("debug enabled = %v, want %v", got, tt.wantDebug)
			}
		})
	}
}

func TestLevelsWriteToTheLogger(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = nil })

	logger.Debug("a debug")
	logger.Info("an info", zap.String("k", "v"))
	logger.Warn("a warning")
	logger.Error("an error")

	want := []struct {
		level   zapcore.Level
		message string
	}{{zapcore.DebugLevel, "a debug"}, {zapcore.InfoLevel, "an info"}, {zapcore.WarnLevel, "a warning"}, {zapcore.ErrorLevel, "an error"}}
	got := logs.All()
	if len(got) != len(want) {
		t.Fatalf("entries = %d, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Level != w.level || got[i].Message != w.message {
			t.Errorf("entry %d = %s %q, want %s %q", i, got[i].Level, got[i].Message, w.level, w.message)
		}
	}
	if got[1].ContextMap()["k"] != "v" {
		t.Errorf("fields = %v", got[0].ContextMap())
	}
}

// Packages log from tests and tools that never called InitLogger.
func TestLevelsAreSafeBeforeInit(t *testing.T) {
	logger.Log = nil
	logger.Debug("x")
	logger.Info("x")
	logger.Warn("x")
	logger.Error("x")
}

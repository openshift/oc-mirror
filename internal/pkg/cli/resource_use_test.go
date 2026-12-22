package cli

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/openshift/oc-mirror/v2/internal/pkg/resources"
)

type captureLogger struct {
	infos []string
	warns []string
}

func (l *captureLogger) Error(msg string, val ...interface{}) {}
func (l *captureLogger) Info(msg string, val ...interface{}) {
	l.infos = append(l.infos, fmt.Sprintf(msg, val...))
}
func (l *captureLogger) Debug(msg string, val ...interface{}) {}
func (l *captureLogger) Trace(msg string, val ...interface{}) {}
func (l *captureLogger) Warn(msg string, val ...interface{}) {
	l.warns = append(l.warns, fmt.Sprintf(msg, val...))
}
func (l *captureLogger) Level(level string) {}
func (l *captureLogger) GetLevel() string   { return "info" }

func TestLogResourceUse(t *testing.T) {
	logger := &captureLogger{}
	logResourceUse(logger, resources.Usage{}, nil, 2*time.Second)
	if len(logger.warns) != 0 {
		t.Fatalf("warnings = %v", logger.warns)
	}
	if len(logger.infos) != 1 {
		t.Fatalf("infos = %v", logger.infos)
	}
	if !strings.Contains(logger.infos[0], "resource use") || !strings.Contains(logger.infos[0], "max memory") || !strings.Contains(logger.infos[0], "cpu ") {
		t.Fatalf("resource summary = %q", logger.infos[0])
	}
}

func TestLogResourceUseWithoutStartSample(t *testing.T) {
	logger := &captureLogger{}
	logResourceUse(logger, resources.Usage{}, errors.New("start failed"), time.Second)
	if len(logger.warns) != 1 {
		t.Fatalf("warnings = %v", logger.warns)
	}
	if len(logger.infos) != 1 || !strings.Contains(logger.infos[0], "cpu average unavailable") || strings.Contains(logger.infos[0], "%") {
		t.Fatalf("resource summary = %q", logger.infos[0])
	}
}

// Keep the production logger interface satisfied by the capture logger.
var _ clog.PluggableLoggerInterface = (*captureLogger)(nil)

package observability

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/go-logr/logr"
)

// Log field names kept stable per OD-2.
const (
	FieldTimestamp  = "ts"
	FieldLevel      = "level"
	FieldMessage    = "msg"
	FieldComponent  = "component"
	FieldController = "controller"
	FieldRequestID  = "requestId"
	FieldReconcile  = "reconcileId"
	FieldNamespace  = "namespace"
	FieldName       = "name"
	FieldOutcome    = "outcome"
	FieldErrorKind  = "errorKind"
	FieldDurationMs = "durationMs"
)

// JSONSink is a logr.LogSink that writes one JSON object per line to w and
// redacts every message and string value before emit.
type JSONSink struct {
	mu     sync.Mutex
	w      io.Writer
	level  int
	name   string
	values []interface{}
}

// NewJSONLogger builds a logr.Logger writing redacted JSON lines to w.
// Verbosity follows logr conventions: 0 is info, >0 is debug (disabled when
// level is 0).
func NewJSONLogger(w io.Writer, level int) logr.Logger {
	return logr.New(&JSONSink{w: w, level: level})
}

// Init receives runtime info.
func (s *JSONSink) Init(logr.RuntimeInfo) {}

// Enabled reports whether the given verbosity is enabled.
func (s *JSONSink) Enabled(level int) bool { return level <= s.level }

// Info writes an info record.
func (s *JSONSink) Info(level int, msg string, keysAndValues ...interface{}) {
	s.emit("INFO", level, msg, nil, keysAndValues...)
}

// Error writes an error record.
func (s *JSONSink) Error(err error, msg string, keysAndValues ...interface{}) {
	s.emit("ERROR", 0, msg, err, keysAndValues...)
}

// WithValues returns a sink with additional key/value pairs.
func (s *JSONSink) WithValues(keysAndValues ...interface{}) logr.LogSink {
	return &JSONSink{
		w:      s.w,
		level:  s.level,
		name:   s.name,
		values: append(append([]interface{}{}, s.values...), keysAndValues...),
	}
}

// WithName returns a sink with an additional name segment.
func (s *JSONSink) WithName(name string) logr.LogSink {
	full := name
	if s.name != "" {
		full = s.name + "/" + name
	}
	return &JSONSink{
		w:      s.w,
		level:  s.level,
		name:   full,
		values: append([]interface{}{}, s.values...),
	}
}

func (s *JSONSink) emit(levelName string, verbosity int, msg string, err error, keysAndValues ...interface{}) {
	record := map[string]interface{}{
		FieldTimestamp: time.Now().UTC().Format(time.RFC3339Nano),
		FieldLevel:     levelName,
		FieldMessage:   Redact(msg),
	}
	if verbosity > 0 {
		record["v"] = verbosity
	}
	if s.name != "" {
		record["logger"] = s.name
	}
	if err != nil {
		record["error"] = Redact(err.Error())
		record[FieldErrorKind] = ErrorKind(err)
	}
	all := append(append([]interface{}{}, s.values...), keysAndValues...)
	for i := 0; i+1 < len(all); i += 2 {
		key, ok := all[i].(string)
		if !ok {
			key = fmt.Sprintf("%v", all[i])
		}
		if isSensitiveKey(key) {
			record[key] = Redacted
			continue
		}
		record[key] = RedactValue(all[i+1])
	}
	line, mErr := json.Marshal(record)
	if mErr != nil {
		line = []byte(fmt.Sprintf(`{"level":"ERROR","msg":"log marshal failed: %s"}`, Redact(mErr.Error())))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w != nil {
		_, _ = s.w.Write(append(line, '\n'))
	}
}

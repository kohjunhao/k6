package log

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collector "go.opentelemetry.io/proto/slim/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

func TestOtelLogOutput(t *testing.T) {
	t.Parallel()
	requests := make(chan *collector.ExportLogsServiceRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/otlp/v1/logs", r.URL.Path)
		assert.Equal(t, "Basic abc=", r.Header.Get("Authorization"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		req := new(collector.ExportLogsServiceRequest)
		assert.NoError(t, proto.Unmarshal(body, req))
		requests <- req
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer server.Close()

	logger := logrus.New()
	logger.SetOutput(io.Discard)

	hook, err := OtelFromConfigLine(logger, "otel="+server.URL+"/otlp/v1/logs,header.Authorization=Basic abc=,level=warn")
	require.NoError(t, err)
	logger.AddHook(hook)
	logger.Info("filtered")
	logger.WithField("source", "console").Warn("last message")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	hook.Listen(ctx)
	require.Len(t, requests, 1)

	batch := (<-requests).GetResourceLogs()
	require.Len(t, batch, 1)

	scopes := batch[0].GetScopeLogs()
	require.Len(t, scopes, 1)

	records := scopes[0].GetLogRecords()
	require.Len(t, records, 1)

	record := records[0]
	assert.Equal(t, "last message", record.GetBody().GetStringValue())
	assert.Equal(t, "SEVERITY_NUMBER_WARN", record.GetSeverityNumber().String())
	require.Len(t, record.GetAttributes(), 1)
	assert.Equal(t, "source", record.Attributes[0].Key)
	assert.Equal(t, "console", record.Attributes[0].Value.GetStringValue())
}

func TestOtelInvalidConfig(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"otel=", "otel=ftp://localhost", "otel=https://", "otel=http://localhost,level=invalid", "otel=http://localhost,unknown=value", "otel=http://localhost,header.=bad"} {
		_, err := OtelFromConfigLine(logrus.New(), line)
		assert.Error(t, err, line)
	}
}

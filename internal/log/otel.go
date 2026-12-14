package log

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/contrib/bridges/otellogrus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"

	"go.k6.io/k6/v2/internal/lib/strvals"
)

type otelHook struct {
	*otellogrus.Hook
	provider *sdklog.LoggerProvider
	fallback logrus.FieldLogger
}

// OtelFromConfigLine builds a batched OTLP/HTTP log output.
// Bare "otel" uses the exporter's standard environment variables and defaults.
func OtelFromConfigLine(fallback logrus.FieldLogger, line string) (AsyncHook, error) {
	var opts []otlploghttp.Option
	levels := logrus.AllLevels
	if line != "otel" {
		tokens, err := strvals.Parse(line)
		if err != nil {
			return nil, errors.New("invalid otel log configuration")
		}
		headers := make(map[string]string)
		for _, token := range tokens {
			switch token.Key {
			case "otel":
				u, err := url.Parse(token.Value)
				if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
					u.User != nil || u.RawQuery != "" || u.Fragment != "" {
					return nil, errors.New("expected an HTTP or HTTPS log endpoint without credentials, query or fragment")
				}
				if u.Path == "" {
					u.Path = "/v1/logs"
				}
				opts = append(opts, otlploghttp.WithEndpointURL(u.String()))
			case "level":
				levels, err = parseLevels(token.Value)
				if err != nil {
					return nil, err
				}
			default:
				name, ok := strings.CutPrefix(token.Key, "header.")
				if !ok || name == "" {
					return nil, fmt.Errorf("unknown otel log config key %q", token.Key)
				}
				headers[name] = token.Value
			}
		}
		if len(headers) > 0 {
			opts = append(opts, otlploghttp.WithHeaders(headers))
		}
	}

	// Let OTEL_SERVICE_NAME override the k6 default.
	res, err := resource.New(context.Background(), resource.WithAttributes(attribute.String("service.name", "k6")), resource.WithFromEnv())
	if err != nil {
		return nil, err
	}
	exporter, err := otlploghttp.New(context.Background(), opts...)
	if err != nil {
		return nil, err
	}
	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
	)
	return &otelHook{
		Hook:     otellogrus.NewHook("go.k6.io/k6", otellogrus.WithLoggerProvider(provider), otellogrus.WithLevels(levels)),
		provider: provider,
		fallback: fallback,
	}, nil
}

func (h *otelHook) Listen(ctx context.Context) {
	<-ctx.Done()
	// Leave time for the command's five-second logger shutdown deadline.
	flush, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := h.provider.Shutdown(flush); err != nil {
		h.fallback.WithError(err).Warn("Failed to flush OpenTelemetry logs")
	}
}

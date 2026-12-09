// Package observe: implementation. Thin, nil-safe facade over
// OpenTelemetry; see doc.go for the contract.
package observe

import (
	"context"
	"io"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	stdoutlog "go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
	stdoutmetric "go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	stdouttrace "go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// Configures the providers installed by Setup.
type Config struct {
	// Service names the resource (required, non-empty).
	Service string
	// Stdout receives trace/span, log, and metric output. Nil
	// discards (still fully functional API, zero output).
	Stdout io.Writer
	// SampleRatio in [0,1] (values outside clamp). Default 1.
	SampleRatio float64
}

// Shutdown releases providers; safe to call more than once (later
// calls are no-ops returning nil).
func Setup(ctx context.Context, cfg Config) (func(context.Context) error, error) {
	if cfg.Service == "" {
		return nil, errEmptyService
	}
	out := cfg.Stdout
	if out == nil {
		out = io.Discard
	}
	res, err := resource.New(ctx,
		resource.WithAttributes(semconv.ServiceName(cfg.Service)),
	)
	if err != nil {
		return nil, err
	}
	ratio := cfg.SampleRatio
	if ratio <= 0 || ratio > 1 {
		if cfg.SampleRatio != 0 {
			ratio = 1
		} else {
			ratio = 1
		}
	}
	texp, err := stdouttrace.New(stdouttrace.WithWriter(out))
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(texp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))),
	)
	mexp, err := stdoutmetric.New(stdoutmetric.WithWriter(out))
	if err != nil {
		_ = tp.Shutdown(ctx)
		return nil, err
	}
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(mexp)),
		sdkmetric.WithResource(res),
	)
	lexp, err := stdoutlog.New(stdoutlog.WithWriter(out))
	if err != nil {
		_ = tp.Shutdown(ctx)
		_ = mp.Shutdown(ctx)
		return nil, err
	}
	lp := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(lexp)),
		sdklog.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	global.SetLoggerProvider(lp)
	var done atomic.Bool
	return func(ctx context.Context) error {
		if done.Swap(true) {
			return nil
		}
		var first error
		if err := tp.Shutdown(ctx); err != nil {
			first = err
		}
		if err := mp.Shutdown(ctx); err != nil && first == nil {
			first = err
		}
		if err := lp.Shutdown(ctx); err != nil && first == nil {
			first = err
		}
		return first
	}, nil
}

type errString string

func (e errString) Error() string { return string(e) }

const errEmptyService = errString("observe: Config.Service required")

// Attr is one sanitized span/log/metric attribute.
type Attr struct {
	Key   string
	Value string
	Num   int64
	IsNum bool
}

// S builds a string attribute (sanitized at use).
func S(key, val string) Attr { return Attr{Key: key, Value: val} }

// I builds an int64 attribute (sanitized at use).
func I(key string, val int64) Attr { return Attr{Key: key, Num: val, IsNum: true} }

// sensitiveKeys is the EXACT denylist (lowercased key match): values
// for these keys never emit. Deliberately exact — substring matching
// would eat legitimate keys (e.g. idempotency keys).
var sensitiveKeys = map[string]bool{
	"token": true, "secret": true, "password": true, "passwd": true,
	"authorization": true, "cookie": true, "sessionid": true,
	"session_id": true, "credential": true, "private_key": true,
}

// maxValueLen truncates string values (cardinality guard).
const maxValueLen = 256

func sanitize(attrs []Attr) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(attrs))
	for _, a := range attrs {
		if sensitiveKeys[strings.ToLower(a.Key)] {
			continue
		}
		if a.IsNum {
			out = append(out, attribute.Int64(a.Key, a.Num))
			continue
		}
		v := a.Value
		if len(v) > maxValueLen {
			v = v[:maxValueLen]
		}
		out = append(out, attribute.String(a.Key, v))
	}
	return out
}

// Span ends a started span. Always non-nil; safe without Setup.
type Span struct{ span oteltrace.Span }

// End finishes the span (no-op when nil or unset-up).
func (s Span) End() {
	if s.span != nil {
		s.span.End()
	}
}

// Start begins a span (attaching the ambient correlation ID when
// present). Safe without Setup (records nothing, returns ctx).
func Start(ctx context.Context, name string, attrs ...Attr) (context.Context, Span) {
	all := attrs
	if id := CorrelationID(ctx); id != "" {
		all = append([]Attr{S("correlation_id", id)}, attrs...)
	}
	tracer := otel.Tracer("t1/observe")
	ctx, span := tracer.Start(ctx, name, oteltrace.WithAttributes(sanitize(all)...))
	return ctx, Span{span: span}
}

// Emit writes one log record. Safe without Setup (dropped).
// Exporter failures never surface (failure ≠ outcome change).
func Emit(ctx context.Context, msg string, attrs ...Attr) {
	var rec otellog.Record
	rec.SetBody(attribute.StringValue(msg))
	rec.AddAttributes(sanitize(attrs)...)
	global.GetLoggerProvider().Logger("t1/observe").Emit(ctx, rec)
}

// Counter returns a monotonically increasing int64 counter. Safe
// without Setup (all Adds are no-ops).
type Counter string

// Add records n (sanitized attrs). Never returns an error.
func (c Counter) Add(ctx context.Context, n int64, attrs ...Attr) {
	ctr, err := otel.Meter("t1/observe").Int64Counter(string(c))
	if err != nil {
		return
	}
	ctr.Add(ctx, n, metric.WithAttributes(sanitize(attrs)...))
}

type ctxKey string

const correlationKey ctxKey = "t1-correlation-id"

// CorrelationCarrierKey is the map key used by Inject/Extract.
const CorrelationCarrierKey = "t1_correlation_id"

// WithCorrelationID attaches id to ctx (empty id clears).
func WithCorrelationID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, correlationKey, id)
}

// CorrelationID returns the ambient id or "".
func CorrelationID(ctx context.Context) string {
	if id, ok := ctx.Value(correlationKey).(string); ok {
		return id
	}
	return ""
}

// Inject copies the ambient correlation ID into carrier (no-op
// when absent).
func Inject(ctx context.Context, carrier map[string]string) {
	if carrier == nil {
		return
	}
	if id := CorrelationID(ctx); id != "" {
		carrier[CorrelationCarrierKey] = id
	}
}

// Extract returns ctx carrying the carrier's id (unchanged ctx
// when absent).
func Extract(carrier map[string]string) context.Context {
	return WithCorrelationID(context.Background(), carrier[CorrelationCarrierKey])
}

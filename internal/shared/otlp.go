package shared

import (
	"context"
	"errors"
	"net/url"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

func NewOTLPExporter(ctx context.Context, endpoint string) (sdktrace.SpanExporter, error) {
	baseURL, err := url.Parse(endpoint)
	if err != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Hostname() == "" {
		return nil, errors.New("OTLP endpoint must be an HTTP or HTTPS URL with a host")
	}

	traceURL := baseURL.JoinPath("v1", "traces")
	exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(traceURL.String()))
	if err != nil {
		return nil, err
	}
	return exporter, nil
}

func NewTracerProvider(ctx context.Context, serviceName, endpoint string) (*sdktrace.TracerProvider, error) {
	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(semconv.SchemaURL, semconv.ServiceName(serviceName)),
	)
	if err != nil {
		return nil, err
	}
	exporter, err := NewOTLPExporter(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	return sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithBatcher(exporter),
	), nil
}

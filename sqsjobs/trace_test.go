package sqsjobs

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/roadrunner-server/api-plugins/v6/jobs"
	"github.com/stretchr/testify/require"
	jprop "go.opentelemetry.io/contrib/propagators/jaeger"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type sqsWireAttr struct {
	DataType    *string `json:"DataType,omitempty"`
	BinaryValue []byte  `json:"BinaryValue,omitempty"`
	StringValue *string `json:"StringValue,omitempty"`
}

type sqsSendPayload struct {
	MessageBody       string                 `json:"MessageBody"`
	QueueURL          string                 `json:"QueueUrl"`
	MessageAttributes map[string]sqsWireAttr `json:"MessageAttributes"`
}

type sqsRecvMessage struct {
	MessageID         string                 `json:"MessageId"`
	ReceiptHandle     string                 `json:"ReceiptHandle"`
	Body              string                 `json:"Body"`
	Attributes        map[string]string      `json:"Attributes,omitempty"`
	MessageAttributes map[string]sqsWireAttr `json:"MessageAttributes,omitempty"`
}

type sqsRecvResponse struct {
	Messages []sqsRecvMessage `json:"Messages"`
}

type fakeSQSHTTPClient struct {
	mu       sync.Mutex
	sent     []sqsSendPayload
	incoming chan sqsRecvMessage
	nextID   int
}

func newFakeSQSHTTPClient() *fakeSQSHTTPClient {
	return &fakeSQSHTTPClient{
		incoming: make(chan sqsRecvMessage, 8),
	}
}

func (f *fakeSQSHTTPClient) Do(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}

	target := req.Header.Get("X-Amz-Target")
	switch target {
	case "AmazonSQS.SendMessage":
		var payload sqsSendPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, err
		}
		f.mu.Lock()
		f.nextID++
		id := fmt.Sprintf("msg-%d", f.nextID)
		f.sent = append(f.sent, payload)
		f.mu.Unlock()

		f.incoming <- sqsRecvMessage{
			MessageID:         id,
			ReceiptHandle:     "rh-" + id,
			Body:              payload.MessageBody,
			MessageAttributes: payload.MessageAttributes,
		}
		return jsonHTTPResponse(`{}`), nil

	case "AmazonSQS.ReceiveMessage":
		select {
		case msg := <-f.incoming:
			data, err := json.Marshal(sqsRecvResponse{Messages: []sqsRecvMessage{msg}})
			if err != nil {
				return nil, err
			}
			return jsonHTTPResponse(string(data)), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}

	default:
		return jsonHTTPResponse(`{}`), nil
	}
}

func jsonHTTPResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/x-amz-json-1.0"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func (f *fakeSQSHTTPClient) sentMessages() []sqsSendPayload {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

type fakeQueue struct {
	items chan jobs.Job
}

func (q *fakeQueue) Insert(item jobs.Job) { q.items <- item }
func (*fakeQueue) Remove(string) []jobs.Job {
	return nil
}
func (q *fakeQueue) ExtractMin() jobs.Job { return <-q.items }
func (q *fakeQueue) Len() uint64          { return uint64(len(q.items)) }

type fakeMessage struct {
	id       string
	name     string
	pipeline string
	payload  []byte
	headers  map[string][]string
	priority int64
}

func (m *fakeMessage) ID() string                   { return m.id }
func (m *fakeMessage) GroupID() string              { return m.pipeline }
func (m *fakeMessage) Priority() int64              { return m.priority }
func (m *fakeMessage) Name() string                 { return m.name }
func (m *fakeMessage) Payload() []byte              { return m.payload }
func (*fakeMessage) Delay() int64                   { return 0 }
func (*fakeMessage) AutoAck() bool                  { return false }
func (m *fakeMessage) UpdatePriority(p int64)       { m.priority = p }
func (m *fakeMessage) Headers() map[string][]string { return m.headers }
func (*fakeMessage) Offset() int64                  { return 0 }
func (*fakeMessage) Partition() int32               { return 0 }
func (*fakeMessage) Topic() string                  { return "" }
func (*fakeMessage) Metadata() string               { return "" }

type stopWatcherHandler struct {
	stopped chan struct{}
	once    sync.Once
}

func (*stopWatcherHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *stopWatcherHandler) Handle(_ context.Context, rec slog.Record) error {
	if rec.Message == "sqs listener was stopped" {
		h.once.Do(func() { close(h.stopped) })
	}
	return nil
}

func (h *stopWatcherHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *stopWatcherHandler) WithGroup(string) slog.Handler      { return h }

func newTraceTestDriver(tp trace.TracerProvider) (*Driver, *fakeSQSHTTPClient, *fakeQueue, chan struct{}) {
	httpClient := newFakeSQSHTTPClient()
	q := &fakeQueue{items: make(chan jobs.Job, 4)}
	stopped := make(chan struct{})

	client := sqs.NewFromConfig(aws.Config{
		Region:           "us-west-1",
		Credentials:      aws.AnonymousCredentials{},
		BaseEndpoint:     aws.String("http://sqs.invalid"),
		HTTPClient:       httpClient,
		RetryMaxAttempts: 1,
	})

	drv := &Driver{
		cond:     sync.Cond{L: &sync.Mutex{}},
		pq:       q,
		log:      slog.New(&stopWatcherHandler{stopped: stopped}),
		tracer:   tp,
		prop:     propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}, jprop.Jaeger{}),
		queue:    aws.String("mail"),
		queueURL: aws.String("http://sqs.invalid/mail"),
		prefetch: 1,
		client:   client,
		pauseCh:  make(chan struct{}),
	}
	drv.msgInFlightLimit.Store(1)

	var pipe jobs.Pipeline = &testPipeline{name: "mail", priority: 10}
	drv.pipeline.Store(&pipe)

	return drv, httpClient, q, stopped
}

func consumeSingleMessage(t *testing.T, drv *Driver, q *fakeQueue, stopped chan struct{}) jobs.Job {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	drv.listen(ctx)

	var item jobs.Job
	select {
	case item = <-q.items:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "timed out waiting for listener item")
	}

	close(drv.pauseCh)
	cancel()

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "timed out waiting for sqs listener stop")
	}

	return item
}

func decodeWireHeaders(t *testing.T, attrs map[string]sqsWireAttr) map[string][]string {
	t.Helper()
	raw, ok := attrs[jobs.RRHeaders]
	require.True(t, ok, "missing rr_headers message attribute")

	var headers map[string][]string
	require.NoError(t, json.Unmarshal(raw.BinaryValue, &headers, jsontext.AllowInvalidUTF8(true)))
	return headers
}

func TestTracePropagationPushAndConsumeActiveOTEL(t *testing.T) {
	const (
		incomingTraceID = "120f8a404939b97f421a85987290fcd2"
		producerSpanID  = "54c68ba15d8bc32d"
	)

	tests := []struct {
		name             string
		inputHeaders     map[string][]string
		extraWantHeaders map[string][]string
		hasParentTrace   bool
		startParentSpan  bool
	}{
		{
			name: "lowercase traceparent, tracestate, and baggage",
			inputHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"tracestate":  {"vendor=value"},
				"baggage":     {"user=alice"},
				"x-custom":    {"keep"},
			},
			extraWantHeaders: map[string][]string{
				"tracestate": {"vendor=value"},
				"baggage":    {"user=alice"},
				"x-custom":   {"keep"},
			},
			hasParentTrace:  true,
			startParentSpan: true,
		},
		{
			name: "canonical Traceparent",
			inputHeaders: map[string][]string{
				"Traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
			},
			hasParentTrace:  true,
			startParentSpan: true,
		},
		{
			name:            "nil headers on Push",
			inputHeaders:    nil,
			startParentSpan: true,
		},
		{
			name:            "background context uses driver tracer on Push",
			inputHeaders:    nil,
			startParentSpan: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
			t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

			drv, httpClient, q, stopped := newTraceTestDriver(tp)

			pushCtx := t.Context()
			if tc.hasParentTrace {
				pushCtx = drv.prop.Extract(pushCtx, headerCarrier(tc.inputHeaders))
			}
			if tc.startParentSpan {
				var sp trace.Span
				pushCtx, sp = tp.Tracer("jobs").Start(pushCtx, "push")
				sp.End()
			}

			msgJob := &fakeMessage{
				id:       "job-1",
				name:     "mail.login",
				pipeline: "mail",
				payload:  []byte(`{"email":"a@b.test"}`),
				headers:  maps.Clone(tc.inputHeaders),
				priority: 1,
			}
			require.NoError(t, drv.Push(pushCtx, msgJob))

			sent := httpClient.sentMessages()
			require.Len(t, sent, 1)

			wireHeaders := decodeWireHeaders(t, sent[0].MessageAttributes)

			var pushSpan, sqsPushSpan tracetest.SpanStub
			for _, s := range exp.GetSpans() {
				switch s.Name {
				case "push":
					pushSpan = s
				case "sqs_push":
					sqsPushSpan = s
				}
			}
			require.Equal(t, "sqs_push", sqsPushSpan.Name)
			if tc.startParentSpan {
				require.Equal(t, pushSpan.SpanContext.TraceID(), sqsPushSpan.SpanContext.TraceID())
				require.Equal(t, pushSpan.SpanContext.SpanID(), sqsPushSpan.Parent.SpanID())
			}
			if tc.hasParentTrace {
				require.Equal(t, incomingTraceID, sqsPushSpan.SpanContext.TraceID().String())
			}

			expectedWire := map[string][]string{
				"traceparent": {
					fmt.Sprintf("00-%s-%s-01", sqsPushSpan.SpanContext.TraceID().String(), sqsPushSpan.SpanContext.SpanID().String()),
				},
				"uber-trace-id": {
					fmt.Sprintf("%s:%s:0:1", sqsPushSpan.SpanContext.TraceID().String(), sqsPushSpan.SpanContext.SpanID().String()),
				},
			}
			maps.Copy(expectedWire, tc.extraWantHeaders)
			require.Equal(t, expectedWire, wireHeaders)

			item := consumeSingleMessage(t, drv, q, stopped)

			var sqsListenerSpan tracetest.SpanStub
			for _, s := range exp.GetSpans() {
				if s.Name == "sqs_listener" {
					sqsListenerSpan = s
				}
			}
			require.Equal(t, "sqs_listener", sqsListenerSpan.Name)
			require.Equal(t, sqsPushSpan.SpanContext.TraceID(), sqsListenerSpan.SpanContext.TraceID())
			require.Equal(t, sqsPushSpan.SpanContext.SpanID(), sqsListenerSpan.Parent.SpanID())

			expectedConsumed := map[string][]string{
				"traceparent": {
					fmt.Sprintf("00-%s-%s-01", sqsListenerSpan.SpanContext.TraceID().String(), sqsListenerSpan.SpanContext.SpanID().String()),
				},
				"uber-trace-id": {
					fmt.Sprintf("%s:%s:0:1", sqsListenerSpan.SpanContext.TraceID().String(), sqsListenerSpan.SpanContext.SpanID().String()),
				},
			}
			maps.Copy(expectedConsumed, tc.extraWantHeaders)
			require.Equal(t, expectedConsumed, item.Headers())

			ctxJSON, err := item.Context()
			require.NoError(t, err)

			var parsed struct {
				Headers map[string][]string `json:"headers"`
			}
			require.NoError(t, json.Unmarshal(ctxJSON, &parsed))
			require.Equal(t, expectedConsumed, parsed.Headers)
		})
	}
}

func TestTracePropagationDirectMessageActiveOTEL(t *testing.T) {
	const (
		traceID             = "120f8a404939b97f421a85987290fcd2"
		staleProducerSpanID = "54c68ba15d8bc32d"
		externalSpanID      = "ad7acdb5412c20d6"
	)

	makeRRMessage := func(t *testing.T, headers map[string][]string) sqsRecvMessage {
		t.Helper()
		rawHeaders, err := json.Marshal(headers, jsontext.AllowInvalidUTF8(true))
		require.NoError(t, err)
		return sqsRecvMessage{
			MessageID:     "direct-1",
			ReceiptHandle: "rh-direct-1",
			Body:          `{"ok":true}`,
			MessageAttributes: map[string]sqsWireAttr{
				jobs.RRID:       {DataType: aws.String(StringType), StringValue: aws.String("job-1")},
				jobs.RRJob:      {DataType: aws.String(StringType), StringValue: aws.String("mail.login")},
				jobs.RRDelay:    {DataType: aws.String(StringType), StringValue: aws.String("0")},
				jobs.RRPriority: {DataType: aws.String(NumberType), StringValue: aws.String("1")},
				jobs.RRAutoAck:  {DataType: aws.String(StringType), StringValue: aws.String("false")},
				jobs.RRHeaders:  {DataType: aws.String(BinaryType), BinaryValue: rawHeaders},
			},
		}
	}

	tests := []struct {
		name             string
		msg              sqsRecvMessage
		wantParentSpanID string
		extraWant        map[string][]string
	}{
		{
			name: "external lowercase traceparent with tracestate and baggage",
			msg: makeRRMessage(t, map[string][]string{
				"traceparent": {"00-" + traceID + "-" + externalSpanID + "-01"},
				"tracestate":  {"vendor=value"},
				"baggage":     {"user=alice"},
			}),
			wantParentSpanID: externalSpanID,
			extraWant: map[string][]string{
				"tracestate": {"vendor=value"},
				"baggage":    {"user=alice"},
			},
		},
		{
			name: "rolling upgrade message with stale lowercase and newer canonical Traceparent",
			msg: makeRRMessage(t, map[string][]string{
				"traceparent": {"00-" + traceID + "-" + staleProducerSpanID + "-01"},
				"Traceparent": {"00-" + traceID + "-" + externalSpanID + "-01"},
			}),
			wantParentSpanID: externalSpanID,
		},
		{
			name: "foreign SQS message with lowercase traceparent attribute and system attributes",
			msg: sqsRecvMessage{
				MessageID:     "foreign-1",
				ReceiptHandle: "rh-foreign-1",
				Body:          `{"ok":true}`,
				Attributes:    map[string]string{ApproximateReceiveCount: "1"},
				MessageAttributes: map[string]sqsWireAttr{
					"traceparent": {DataType: aws.String(StringType), StringValue: aws.String("00-" + traceID + "-" + externalSpanID + "-01")},
				},
			},
			wantParentSpanID: externalSpanID,
			extraWant: map[string][]string{
				ApproximateReceiveCount: {"1"},
			},
		},
		{
			name: "nil RRHeaders starts root span without panicking",
			msg:  makeRRMessage(t, nil),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
			t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

			drv, httpClient, q, stopped := newTraceTestDriver(tp)
			httpClient.incoming <- tc.msg

			item := consumeSingleMessage(t, drv, q, stopped)

			spans := exp.GetSpans()
			require.Len(t, spans, 1)
			sp := spans[0]
			require.Equal(t, "sqs_listener", sp.Name)

			if tc.wantParentSpanID != "" {
				require.Equal(t, traceID, sp.SpanContext.TraceID().String())
				require.Equal(t, tc.wantParentSpanID, sp.Parent.SpanID().String())
			} else {
				require.False(t, sp.Parent.IsValid())
			}

			expected := map[string][]string{
				"traceparent": {
					fmt.Sprintf("00-%s-%s-01", sp.SpanContext.TraceID().String(), sp.SpanContext.SpanID().String()),
				},
				"uber-trace-id": {
					fmt.Sprintf("%s:%s:0:1", sp.SpanContext.TraceID().String(), sp.SpanContext.SpanID().String()),
				},
			}
			maps.Copy(expected, tc.extraWant)
			require.Equal(t, expected, item.Headers())
		})
	}
}

func TestTracePropagationNonRecordingOTEL(t *testing.T) {
	const (
		incomingTraceID = "120f8a404939b97f421a85987290fcd2"
		producerSpanID  = "54c68ba15d8bc32d"
	)

	neverTP := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.NeverSample()))
	t.Cleanup(func() { _ = neverTP.Shutdown(context.Background()) })

	tests := []struct {
		name                string
		tracer              trace.TracerProvider
		inputHeaders        map[string][]string
		hasParentTrace      bool
		wantWireHeaders     map[string][]string
		wantConsumedHeaders map[string][]string
	}{
		{
			name:   "noop tracer preserves lowercase traceparent without adding canonical or jaeger headers",
			tracer: noop.NewTracerProvider(),
			inputHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"x-custom":    {"keep"},
			},
			hasParentTrace: true,
			wantWireHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"x-custom":    {"keep"},
			},
			wantConsumedHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"x-custom":    {"keep"},
			},
		},
		{
			name:            "noop tracer adds no trace headers to empty headers",
			tracer:          noop.NewTracerProvider(),
			inputHeaders:    nil,
			wantWireHeaders: map[string][]string{},
		},
		{
			name:   "never-sampled SDK tracer preserves lowercase traceparent without injecting unrecorded span",
			tracer: neverTP,
			inputHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"x-custom":    {"keep"},
			},
			hasParentTrace: true,
			wantWireHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"x-custom":    {"keep"},
			},
			wantConsumedHeaders: map[string][]string{
				"traceparent": {"00-" + incomingTraceID + "-" + producerSpanID + "-01"},
				"x-custom":    {"keep"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			drv, httpClient, q, stopped := newTraceTestDriver(tc.tracer)

			parentCtx := t.Context()
			if tc.hasParentTrace {
				parentCtx = drv.prop.Extract(parentCtx, headerCarrier(tc.inputHeaders))
			}

			msgJob := &fakeMessage{
				id:       "job-1",
				name:     "mail.login",
				pipeline: "mail",
				payload:  []byte(`{"email":"a@b.test"}`),
				headers:  maps.Clone(tc.inputHeaders),
				priority: 1,
			}
			require.NoError(t, drv.Push(parentCtx, msgJob))

			sent := httpClient.sentMessages()
			require.Len(t, sent, 1)
			wireHeaders := decodeWireHeaders(t, sent[0].MessageAttributes)
			require.Equal(t, tc.wantWireHeaders, wireHeaders)

			item := consumeSingleMessage(t, drv, q, stopped)
			if len(tc.wantConsumedHeaders) == 0 {
				require.Empty(t, item.Headers())
				return
			}
			require.Equal(t, tc.wantConsumedHeaders, item.Headers())
		})
	}
}

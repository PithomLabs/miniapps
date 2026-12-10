package demo

import (
	"errors"

	"github.com/PithomLabs/miniapp-studio/sdk"
)

// App is the registered demo Miniapp (built once at init).
var App = sdk.New("distance-demo")

// CreateRequest asks for one service request (caller-stable ID).
type CreateRequest struct {
	RequestID string `json:"request_id"`
	Title     string `json:"title"`
}

// ServiceRequest is one stored request.
type ServiceRequest struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// GetRequest fetches one request by ID.
type GetRequest struct {
	RequestID string `json:"request_id"`
}

// AckRequest asks for one acknowledgement Job on a request.
type AckRequest struct {
	RequestID string `json:"request_id"`
}

var (
	errBadCreate   = errors.New("demo: request needs an id and a title")
	errNotFound    = errors.New("demo: request not found")
	errEmptyAck    = errors.New("demo: acknowledge needs a request id")
	errDuplicateID = errors.New("demo: request id taken")
)

// RequestKey derives Command idempotency keys (same-file rule).
func RequestKey(in CreateRequest) string { return "request:" + in.RequestID }

// GetKey derives Query dedup keys (same namespace: same object).
func GetKey(q GetRequest) string { return "request:" + q.RequestID }

// AckKey derives Job idempotency keys (same-file rule).
func AckKey(in AckRequest) string { return "ack:" + in.RequestID }

// CreateSpec is the request.create declaration.
var CreateSpec = sdk.Spec[CreateRequest]{
	Permission: "request.create",
	LogicalKey: RequestKey,
}

// GetSpec is the request.get declaration.
var GetSpec = sdk.Spec[GetRequest]{
	Permission: "request.read",
	LogicalKey: GetKey,
}

// NotifyCap is the declared acknowledgement capability (bound by
// the host to the configured notify endpoint in WP4; the WP3 Job
// binding carries the declaration, execution waits for WP4).
var NotifyCap = sdk.CapabilityRef{ID: "demo.notify"}

// AckSpec is the request.acknowledge declaration (Class B:
// LogicalKey + Uses + Version, engine-enforced).
var AckSpec = sdk.Spec[AckRequest]{
	Permission: "request.acknowledge",
	LogicalKey: AckKey,
	Uses:       []sdk.CapabilityRef{NotifyCap},
	Version:    1,
}

// CreateHandler creates one request and atomically starts its
// acknowledgement Job (tx-scoped continuation: Start runs inside
// this Command's transaction — a later failure rolls the Job back
// with the row, proven by the duplicate-PK atomicity test).
// Order is Start-before-insert DELIBERATELY: observers see
// all-or-nothing either way, and this order makes the rollback
// injectable (duplicate PK after a successful Start).
func CreateHandler(w sdk.Writer, in CreateRequest) (ServiceRequest, error) {
	if in.RequestID == "" || in.Title == "" {
		return ServiceRequest{}, errBadCreate
	}
	if _, err := sdk.Start(w, "ack", AckRef, AckRequest{RequestID: in.RequestID}); err != nil {
		return ServiceRequest{}, err
	}
	if err := insertRequest(w, in.RequestID, in.Title); err != nil {
		return ServiceRequest{}, err
	}
	return ServiceRequest{ID: in.RequestID, Title: in.Title, Status: "new"}, nil
}

// GetHandler reads one request (tenant-scoped; foreign rows miss).
func GetHandler(r sdk.Reader, q GetRequest) (ServiceRequest, error) {
	if q.RequestID == "" {
		return ServiceRequest{}, errNotFound
	}
	return getRequest(r, q.RequestID)
}

// AckHandler acknowledges one request (WP3: bound shell — the Job
// enqueues and binds, but no worker executes it until WP4 wires
// the capability + fx driver execution. The Effect call below is
// the real WP4 body, landed early so WP3 binds the true shape).
func AckHandler(ctx sdk.Task, in AckRequest) error {
	if in.RequestID == "" {
		return &sdk.BusinessError{Err: errEmptyAck}
	}
	_, err := sdk.Effect(ctx, "notify", NotifyCap, in)
	return err
}

// Refs for host wiring (typed operation references).
var (
	CreateRef = sdk.Command[CreateRequest, ServiceRequest](App, "request.create", CreateSpec, CreateHandler)
	GetRef    = sdk.Query[GetRequest, ServiceRequest](App, "request.get", GetSpec, GetHandler)
	AckRef    = sdk.Job[AckRequest](App, "request.acknowledge", AckSpec, AckHandler)
)

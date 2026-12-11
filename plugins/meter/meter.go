// Package meter is a test plugin for plugin contract 2 (#1698): objects that
// report what they used. It runs nothing. A job is charged an estimate of 4
// GPU hours a month when it starts, and "job-finish" says what it really
// used; a scratch area is charged 1 GiB, and "scratch-set" says what it holds
// now, as an S3 bucket's size would. ReportUsage hands those numbers to
// carrel. Use it on a test site to see refunds, top-ups, monthly periods and
// limits work end to end; it is not for production.
package meter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/zyx-tw/carrel/internal/pluginpb"
)

// Version is the plugin's version; the build may set it.
var Version = "0.1.0"

// Contract is the contract revision the plugin speaks.
const Contract = 2

const (
	objectSchema = `{"type":"object","properties":{"machine":{"type":"string"},"name":{"type":"string","minLength":1,"maxLength":32}},"required":["machine","name"],"additionalProperties":false}`
	finishSchema = `{"type":"object","properties":{"machine":{"type":"string"},"name":{"type":"string","minLength":1,"maxLength":32},"used_hours":{"type":"number","minimum":0,"maximum":10000}},"required":["machine","name","used_hours"],"additionalProperties":false}`
	setSchema    = `{"type":"object","properties":{"machine":{"type":"string"},"name":{"type":"string","minLength":1,"maxLength":32},"gb":{"type":"number","minimum":0,"maximum":100000}},"required":["machine","name","gb"],"additionalProperties":false}`
)

// object is what the plugin knows of one object, by its reservation.
type object struct {
	// Key is the idempotency key of the create that made it.
	Key    string             `json:"key"`
	Amount map[string]float64 `json:"amount,omitempty"`
	Final  bool               `json:"final,omitempty"`
	// Outcome is how a finished job ended.
	Outcome string `json:"outcome,omitempty"`
}

type state struct {
	Runs    map[string]*pluginpb.Operation `json:"runs"`
	Objects map[string]*object             `json:"objects"`
}

// Server serves the contract, keeping its state in one file of dir.
type Server struct {
	pluginpb.UnimplementedPluginServer
	dir      string
	timeZone string
	mu       sync.Mutex
}

// NewServer keeps state in $STATE_DIRECTORY; months start in timeZone.
func NewServer(timeZone string) *Server {
	return &Server{dir: os.Getenv("STATE_DIRECTORY"), timeZone: timeZone}
}

func (s *Server) Describe(context.Context, *pluginpb.DescribeRequest) (*pluginpb.DescribeResponse, error) {
	op := func(name, effect, kind, schema, description string) *pluginpb.OperationType {
		return &pluginpb.OperationType{Name: name, Description: description, ParamsSchema: schema, Member: true,
			ObjectKind: kind, ObjectEffect: effect, ObjectParam: "name"}
	}
	return &pluginpb.DescribeResponse{Name: "meter", Version: Version, Contract: Contract,
		Quota: []*pluginpb.QuotaDimension{
			{Name: "gpu_hours", DefaultLimit: 10, Unit: "h", Period: "month", PeriodTimeZone: s.timeZone},
			{Name: "scratch_gb", DefaultLimit: 50, Unit: "GiB"},
		},
		Objects: []*pluginpb.ObjectKind{
			{Name: "job", Charges: []*pluginpb.Charge{{Dimension: "gpu_hours", Amount: 4}}},
			{Name: "scratch", Charges: []*pluginpb.Charge{{Dimension: "scratch_gb", Amount: 1}}},
		},
		Operations: []*pluginpb.OperationType{
			op("job-start", "create", "job", objectSchema, "Start a test job, charged an estimate of 4 GPU hours."),
			op("job-finish", "use", "job", finishSchema, "Say how many GPU hours a test job used; carrel charges that instead."),
			op("job-delete", "delete", "job", objectSchema, "Delete a test job; its GPU hours stay charged this month."),
			op("scratch-create", "create", "scratch", objectSchema, "Make a test scratch area, charged 1 GiB."),
			op("scratch-set", "use", "scratch", setSchema, "Say how many GiB a test scratch area holds now."),
			op("scratch-delete", "delete", "scratch", objectSchema, "Delete a test scratch area."),
		}}, nil
}

func (s *Server) Probe(context.Context, *pluginpb.ProbeRequest) (*pluginpb.ProbeResponse, error) {
	if s.dir == "" {
		return &pluginpb.ProbeResponse{Reason: "STATE_DIRECTORY is not set"}, nil
	}
	return &pluginpb.ProbeResponse{Supported: true, Reason: "test plugin: runs nothing"}, nil
}

func (s *Server) path() string { return filepath.Join(s.dir, "meter.json") }

func (s *Server) load() (*state, error) {
	st := &state{Runs: map[string]*pluginpb.Operation{}, Objects: map[string]*object{}}
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, err
	}
	return st, nil
}

// save writes a temporary file and renames it over the state.
func (s *Server) save(st *state) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := s.path() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path())
}

func (s *Server) StartOperation(_ context.Context, r *pluginpb.StartRequest) (*pluginpb.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir == "" {
		return nil, status.Error(codes.Unavailable, "STATE_DIRECTORY is not set")
	}
	st, err := s.load()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if op, ok := st.Runs[r.IdempotencyKey]; ok {
		return op, nil
	}
	if r.Reservation == "" {
		return nil, status.Error(codes.InvalidArgument, "an object operation needs a reservation")
	}
	var p struct {
		UsedHours *float64 `json:"used_hours"`
		GB        *float64 `json:"gb"`
	}
	if err := json.Unmarshal([]byte(r.Params), &p); err != nil {
		return nil, status.Error(codes.InvalidArgument, "params are not a JSON object")
	}
	op := &pluginpb.Operation{IdempotencyKey: r.IdempotencyKey, State: "succeeded", Done: true, Progress: 100, Result: "{}"}
	if r.DryRun {
		return op, nil
	}
	o := st.Objects[r.Reservation]
	switch r.Operation {
	case "job-start", "scratch-create":
		st.Objects[r.Reservation] = &object{Key: r.IdempotencyKey}
	case "job-finish", "scratch-set":
		if o == nil {
			op.State, op.Error, op.ErrorCode = "failed", "no such object", "not_found"
			break
		}
		if r.Operation == "job-finish" {
			o.Amount, o.Final, o.Outcome = map[string]float64{"gpu_hours": *p.UsedHours}, true, "succeeded"
		} else {
			o.Amount = map[string]float64{"scratch_gb": *p.GB}
		}
	case "job-delete", "scratch-delete":
		// The object's usage stays: carrel may still ask about a deleted
		// job. A deleted scratch area holds nothing.
		if o != nil && r.Operation == "scratch-delete" {
			o.Amount, o.Final = map[string]float64{"scratch_gb": 0}, true
		}
	default:
		return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("no operation %q", r.Operation))
	}
	st.Runs[r.IdempotencyKey] = op
	if err := s.save(st); err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	return op, nil
}

func (s *Server) GetOperation(_ context.Context, r *pluginpb.GetRequest) (*pluginpb.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	op, ok := st.Runs[r.IdempotencyKey]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "no operation %q", r.IdempotencyKey)
	}
	return op, nil
}

func (s *Server) Cancel(ctx context.Context, r *pluginpb.CancelRequest) (*pluginpb.Operation, error) {
	return s.GetOperation(ctx, &pluginpb.GetRequest{IdempotencyKey: r.IdempotencyKey})
}

// ReportUsage answers for each object asked about that has a number yet,
// under the key of the create that made it.
func (s *Server) ReportUsage(_ context.Context, r *pluginpb.UsageRequest) (*pluginpb.UsageResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	out := &pluginpb.UsageResponse{}
	for _, q := range r.Objects {
		o := st.Objects[q.Reservation]
		if o == nil || o.Key != q.IdempotencyKey || o.Amount == nil {
			continue
		}
		out.Objects = append(out.Objects, &pluginpb.ObjectUsage{Reservation: q.Reservation, IdempotencyKey: q.IdempotencyKey, Amount: o.Amount, Final: o.Final, Outcome: o.Outcome})
	}
	return out, nil
}

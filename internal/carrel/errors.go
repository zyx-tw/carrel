package carrel

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Every failure has an id a person can quote (#1753). One HTTP request, or
// one tool call that came another way, has one id: 32 hex digits, so it is
// also the trace id of the call's span and log records. It leaves as the
// X-Request-Id header of every answer and as error_id in every error; an
// operation's error_id is the operation's own id. error_get finds what the
// control plane kept under it.
const (
	errorKind       = "errors"
	requestIDHeader = "X-Request-Id"
	// errorsKept and errorDays bound the records: a caller that fails in a
	// loop pushes out old ones, never fills the disk.
	errorsKept = 2000
	errorDays  = 30
	// stackKept bounds a stack, from its start: the frame that failed is at
	// the top, the HTTP server's are at the end.
	stackKept = 16 << 10
)

// trace is one call's id, and the bug it hit, if it did.
type trace struct {
	id  string
	mu  sync.Mutex
	bug D
}

type traceKey struct{}

func withTrace(ctx context.Context, id string) (context.Context, *trace) {
	t := &trace{id: id}
	return context.WithValue(ctx, traceKey{}, t), t
}

func traceOf(ctx context.Context) *trace {
	t, _ := ctx.Value(traceKey{}).(*trace)
	return t
}

// errorID is the id of the call ctx belongs to, or "".
func errorID(ctx context.Context) string {
	if t := traceOf(ctx); t != nil {
		return t.id
	}
	return ""
}

// newErrorID does not read randomSource: an id is no part of what the golden
// tests repeat.
func newErrorID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// withErrorID puts the id into an error result that has none.
func withErrorID(result D, id string) D {
	e := obj(result["error"])
	if id == "" || len(e) == 0 || e["error_id"] != nil {
		return result
	}
	return merge(result, D{"error": merge(e, D{"error_id": id})})
}

// firstBytes is the first n bytes of s, cut at a whole character.
func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// logPanic reports a recovered value that is neither a Failure nor a Waiting:
// a bug, which failureResult hides behind code internal. Call it inside the
// deferred recover so the stack still holds the panic site. The call's trace
// keeps it too, for the error record.
func logPanic(ctx context.Context, site string, v any, attrs ...any) {
	switch v.(type) {
	case nil, Failure, Waiting:
		return
	}
	bug := D{"site": site, "error_type": fmt.Sprintf("%T", v), "error": describe(v), "stack": firstBytes(string(debug.Stack()), stackKept)}
	if t := traceOf(ctx); t != nil {
		t.mu.Lock()
		t.bug = bug
		t.mu.Unlock()
		attrs = append(attrs, "error_id", t.id)
	}
	slog.ErrorContext(ctx, "unexpected_panic", append([]any{"site", bug["site"], "error_type", bug["error_type"], "error", bug["error"], "stack", bug["stack"]}, attrs...)...)
}

// attemptLogged is attempt that logs a non-Failure panic with its stack.
func attemptLogged(site string, f func()) any {
	return attemptTraced(context.Background(), site, f)
}

// attemptTraced is attemptLogged for a call that has a trace.
func attemptTraced(ctx context.Context, site string, f func()) (err any) {
	defer func() { err = recover(); logPanic(ctx, site, err) }()
	f()
	return nil
}

// callerLeft reports whether a read failed only because its caller left: a
// closed page or a client that gave up cancels the request, and the node or
// database read under it stops with an error of its own (#1741). A fault in
// the code is still a fault, and so is a change cut off halfway.
func callerLeft(ctx context.Context, tool string, args D, v any) bool {
	if !errors.Is(ctx.Err(), context.Canceled) || named("mutations", tool) && !boolean(args["dry_run"]) {
		return false
	}
	if f, ok := v.(Failure); ok {
		return obj(f.Result["error"])["code"] == "backend_unavailable"
	}
	err, ok := v.(error)
	var bug runtime.Error
	return ok && !errors.As(err, &bug)
}

var errCallerLeft = Failure{D{"ok": false, "error": D{"code": "cancelled", "message": "The caller left before the answer was ready", "recovery": "retry"}}}

// isFault says whether an error result is the service's fault rather than a
// refusal the caller can act on: what the alerts and the status page count.
func isFault(result D) bool {
	if boolean(result["ok"]) || obj(result["error"])["code"] == "cancelled" {
		return false
	}
	return failureLevel(Failure{result}) >= slog.LevelError
}

// recordError keeps one failed call for error_get. It stores no arguments and
// no result: the audit row has the arguments, with secrets out.
func (p *Platform) recordError(id string, d D, bug D) {
	if id == "" {
		return
	}
	d = merge(d, D{"id": id, "at": now(), "version": Version})
	if bug != nil {
		d["bug"] = bug
	}
	if problem := attempt(func() { p.Store.SitePut(errorKind, id, d) }); problem != nil {
		slog.Warn("error_record_failed", "error_id", id, "error", describe(problem))
	}
}

// taken gives the bug of the trace.
func (t *trace) taken() D {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.bug
}

// callFailed stamps a failed tool call with its id and keeps it.
func (p *Platform) callFailed(ctx context.Context, tool string, tenant int, who, result D) D {
	t := traceOf(ctx)
	result = withErrorID(result, t.id)
	e := obj(result["error"])
	d := D{"tool": tool, "actor": who["sub"], "code": e["code"], "message": e["message"], "fault": isFault(result)}
	if tenant > 0 {
		d["tenant_n"] = tenant
	}
	// The site it failed on: the status page counts a fault against that
	// site's part alone (#1923).
	if site := str(e["site"]); site != "" {
		d["site"] = site
	}
	if id := str(e["error_id"]); id != t.id {
		// The call reports another call's error, such as an operation's.
		d["error_id"] = id
	}
	p.recordError(t.id, d, t.taken())
	return result
}

// PruneErrors drops the records past their days or their number.
func (s *Store) PruneErrors() {
	s.Exec("DELETE FROM site WHERE kind=? AND json_extract(data,'$.at')<?", errorKind, now()-errorDays*86400)
	s.Exec("DELETE FROM site WHERE kind=? AND id NOT IN (SELECT id FROM site WHERE kind=? ORDER BY json_extract(data,'$.at') DESC LIMIT ?)", errorKind, errorKind, errorsKept)
}

// errorGet is everything kept under one error id: the record with the stack
// of a bug, the call's audit rows and the operation of that id.
func (e *Execution) errorGet(id string) D {
	out := D{"error_id": id, "trace_id": id}
	found := false
	if r := e.S.SiteGet(errorKind, id); r != nil {
		out["record"], found = e.errorView(r, true), true
	}
	if op := e.S.Get("operations", id); op != nil {
		out["operation"] = merge(pick(op, "id", "tool", "state", "phase", "attempts", "error"), D{"tenant": e.tenantSlug(op["tenant_n"])})
		found = true
	}
	rows := e.S.Rows("SELECT * FROM audit WHERE json_extract(args,'$.error_id')=? OR json_extract(args,'$.operation')=? ORDER BY id", id, id)
	if len(rows) > 0 {
		found = true
	}
	out["audit"] = rows
	if !found {
		failSaying("not_found", "error_id", "Nothing is kept under this error id; records last {days} days", D{"days": errorDays}, D{"recovery": "revise_request"})
	}
	return out
}

// errorList is the newest records, without stacks.
func (e *Execution) errorList(faults bool) D {
	q := "SELECT data FROM site WHERE kind=?"
	if faults {
		q += " AND json_extract(data,'$.fault')=1"
	}
	list := []D{}
	for _, r := range e.S.Rows(q+" ORDER BY json_extract(data,'$.at') DESC LIMIT 50", errorKind) {
		list = append(list, e.errorView(decode(str(r["data"])), false))
	}
	return D{"errors": list}
}

func (e *Execution) errorView(r D, full bool) D {
	out := merge(without(r, "id", "at", "tenant_n", "bug"), D{"at": eventTime(r["at"])})
	if out["error_id"] == nil {
		out["error_id"] = r["id"]
	}
	if r["tenant_n"] != nil {
		out["tenant"] = e.tenantSlug(r["tenant_n"])
	}
	if bug := obj(r["bug"]); len(bug) > 0 {
		if full {
			out["bug"] = bug
		} else {
			out["bug"] = bug["error"]
		}
	}
	return out
}

func (e *Execution) tenantSlug(n any) any {
	if t := e.S.TenantN(integer(n)); t != nil {
		return t["slug"]
	}
	return nil
}

// traced is the outermost handler: it gives each request its id and turns a
// panic no handler caught into a 500 that names it.
func (a *App) traced(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, t := withTrace(r.Context(), newErrorID())
		w.Header().Set(requestIDHeader, t.id)
		sent := &sentWriter{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			logPanic(ctx, "http", v, "path", r.URL.Path)
			result := a.Platform.failureResult(v)
			e := obj(result["error"])
			a.Platform.recordError(t.id, D{"route": r.Method + " " + r.URL.Path, "code": e["code"], "message": e["message"], "fault": isFault(result)}, t.taken())
			if sent.status != 0 {
				// Part of an answer is out: closing the connection is the only
				// way left to say it is not whole.
				panic(http.ErrAbortHandler)
			}
			if a.web != nil && r.Method == "GET" && strings.Contains(r.Header.Get("Accept"), "text/html") {
				a.web.statusPage(w, 500, "Something went wrong", "", `<a class="btn outline" href="/">Go home</a>`)
				return
			}
			jsonResponse(w, 500, result)
		}()
		next.ServeHTTP(sent, r.WithContext(ctx))
	})
}

// sentWriter knows whether an answer has begun. It keeps what handlers ask of
// the server's own writer: flushing a stream and taking over a connection.
type sentWriter struct {
	http.ResponseWriter
	status int
}

func (s *sentWriter) WriteHeader(status int) {
	if s.status == 0 && status >= 200 {
		s.status = status
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *sentWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = 200
	}
	return s.ResponseWriter.Write(b)
}

func (s *sentWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *sentWriter) Flush() {
	if s.status == 0 {
		s.status = 200
	}
	_ = http.NewResponseController(s.ResponseWriter).Flush()
}

func (s *sentWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(s.ResponseWriter).Hijack()
	if err == nil {
		s.status = http.StatusSwitchingProtocols
	}
	return c, rw, err
}

// sharedRead is the context of a read several callers wait on. It outlives
// the caller who started it, so one who leaves does not fail the others; the
// time limit is the adapter's longest for a read.
func sharedRead(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
}

// Package pluginreport is the plugin report a node agent sends in every
// claim and the control plane keeps per node: what each plugin on the node
// declares, the bounds on it, and the usage a plugin reports for its
// objects. The agent and the control plane both import it, so the agent
// does not build the control plane in (#2039). The limits the plugin SDK
// also states come from its contract package, so there is one source.
package pluginreport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zyx-tw/carrel-plugins/sdk/contract"
	"github.com/zyx-tw/carrel/internal/value"
)

// Contracts are the contract revisions agents serve: the current one and
// the previous one. Contract 2 adds ReportUsage and periodic dimensions
// (#1698); a contract 1 plugin is never asked for usage.
var Contracts = contract.Revisions

// UsageContract is the first contract a plugin answers ReportUsage in.
const UsageContract = 2

// Periods are the periods a plugin dimension may count in.
var Periods = contract.Periods

// Holds are the actions an object kind may hold back on its machine.
var Holds = contract.Holds

// Bounds on what an agent may report, so a bad plugin cannot grow a claim.
const (
	MaxPlugins    = 32
	MaxOperations = contract.MaxOperations
	// MaxKinds bounds a plugin's quota dimensions and object kinds, and a
	// kind's charges.
	MaxKinds  = contract.MaxKinds
	MaxSchema = contract.MaxSchema
	// MaxOutputColumns bounds an operation's output_columns.
	MaxOutputColumns = contract.MaxOutputColumns
	// MaxText bounds a version, a description or a reason.
	MaxText = contract.MaxText
	// MaxReport bounds the whole report as JSON, well inside a claim beside
	// the ids the agent holds.
	MaxReport = 256 << 10
)

// ActionOutput is the list in an action's result and the fields of a row in
// the order to show them, as "output" in contract.json and output_list and
// output_columns in a plugin's description (#1754).
type ActionOutput struct {
	List    string   `json:"list"`
	Columns []string `json:"columns"`
}

// Operation is one operation a plugin declares.
type Operation struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Params      json.RawMessage `json:"params_schema"`
	Member      bool            `json:"member,omitempty"`
	ReadOnly    bool            `json:"read_only,omitempty"`
	Destructive bool            `json:"destructive,omitempty"`
	Idempotent  bool            `json:"idempotent,omitempty"`
	Toolset     string          `json:"toolset,omitempty"`
	// DryRun: the plugin honours dry_run on a start of this operation.
	DryRun bool `json:"dry_run,omitempty"`
	// The object the operation acts on (#663): a kind of the plugin's
	// Objects, the effect (create, delete or use) and the parameter that
	// names the object.
	ObjectKind   string `json:"object_kind,omitempty"`
	ObjectEffect string `json:"object_effect,omitempty"`
	ObjectParam  string `json:"object_param,omitempty"`
	// Stopped: the machine is stopped while it runs; Rewinds: it may bring
	// the disk back to an earlier state.
	Stopped bool `json:"stopped,omitempty"`
	Rewinds bool `json:"rewinds,omitempty"`
	// Confirm: the caller repeats the object's name in "confirm".
	Confirm bool `json:"confirm,omitempty"`
	// MaxSeconds: the longest the operation may run. Zero, a negative
	// value or one above carrel's maximum means the carrel maximum.
	MaxSeconds int `json:"max_seconds,omitempty"`
	// Output is how a result that lists things reads as a table, or nil.
	Output *ActionOutput `json:"output,omitempty"`
}

// Quota is a quota dimension a plugin's objects are charged to.
type Quota struct {
	Name         string  `json:"name"`
	DefaultLimit float64 `json:"default_limit"`
	Unit         string  `json:"unit,omitempty"`
	// Measured: a fresh storage sample counts what the tenant's disk
	// objects hold, not what they were charged.
	Measured bool `json:"measured,omitempty"`
	// Period: "" or "month" (#1698). A periodic dimension counts what the
	// tenant was charged in the current period, deleted objects too.
	// PeriodTimeZone is the IANA zone the period starts in; "" is UTC.
	Period         string `json:"period,omitempty"`
	PeriodTimeZone string `json:"period_time_zone,omitempty"`
	// Title is the name people read (CheckQuotaTitle); "" shows Name.
	Title string `json:"title,omitempty"`
	// PerSite: the dimension counts each site on its own, as vcpu does
	// (#2041); without it, once per tenant over every site.
	PerSite bool `json:"per_site,omitempty"`
}

// MaxQuotaTitle bounds a dimension's title, in characters.
const MaxQuotaTitle = contract.MaxQuotaTitle

// CheckQuotaTitle returns a dimension's title, or "" when it is too long or
// not printable text.
func CheckQuotaTitle(s string) string {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxQuotaTitle || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}

// Charge is what one object charges to a dimension: Amount, or Amount times
// the machine's Per (cpu, memory_mb or disk_gb).
type Charge struct {
	Dimension string  `json:"dimension"`
	Amount    float64 `json:"amount"`
	Per       string  `json:"per,omitempty"`
}

// ObjectKind is a kind of object carrel keeps a record of.
type ObjectKind struct {
	Name    string   `json:"name"`
	Charges []Charge `json:"charges,omitempty"`
	Holds   []string `json:"holds,omitempty"`
	Disk    bool     `json:"disk,omitempty"`
	// Gone: a record of this kind stands for a machine that has left the
	// cluster (a frozen machine), not for an object on a live one.
	Gone bool `json:"gone,omitempty"`
	// Schedule: carrel starts an operation on each ready object of the kind
	// by itself, once per interval on each machine (#2041).
	Schedule *Schedule `json:"schedule,omitempty"`
}

// Schedule is an operation carrel runs on a kind's objects by itself.
type Schedule struct {
	Operation     string `json:"operation"`
	IntervalHours uint32 `json:"interval_hours"`
}

// Info is one plugin as an agent found it. A plugin that does not answer,
// or speaks a contract the agent does not serve, is reported with Supported
// false and the reason.
type Info struct {
	Name       string       `json:"name"`
	Version    string       `json:"version,omitempty"`
	Contract   uint32       `json:"contract,omitempty"`
	Operations []Operation  `json:"operations,omitempty"`
	Quota      []Quota      `json:"quota,omitempty"`
	Objects    []ObjectKind `json:"objects,omitempty"`
	Supported  bool         `json:"supported"`
	Reason     string       `json:"reason,omitempty"`
}

// Kind is the plugin's object kind of that name.
func (pl Info) Kind(name string) (ObjectKind, bool) {
	for _, k := range pl.Objects {
		if k.Name == name {
			return k, true
		}
	}
	return ObjectKind{}, false
}

// nameRE is a plugin's name: its socket is <name>.sock and its tools will
// carry the name.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// dimensionRE is a quota dimension's name, as carrel's own are.
var dimensionRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Name reports whether s is a valid plugin name.
func Name(s string) bool { return nameRE.MatchString(s) }

// Dimension reports whether s is a valid quota dimension name.
func Dimension(s string) bool { return dimensionRE.MatchString(s) }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

// checkPeriod says what is wrong with a dimension's period, or "".
func checkPeriod(q Quota) string {
	if !slices.Contains(Periods, q.Period) {
		return fmt.Sprintf("period must be empty or month, not %q", q.Period)
	}
	if q.Period != "" && q.Measured {
		return "a measured dimension counts what disks hold now and has no period"
	}
	if q.PeriodTimeZone == "" {
		return ""
	}
	if q.Period == "" {
		return "period_time_zone needs a period"
	}
	if WireLen(q.PeriodTimeZone) > 64 || q.PeriodTimeZone == "Local" {
		return fmt.Sprintf("period_time_zone %q is not an IANA zone such as UTC or Asia/Taipei", q.PeriodTimeZone)
	}
	if _, err := time.LoadLocation(q.PeriodTimeZone); err != nil {
		return fmt.Sprintf("period_time_zone %q is not an IANA zone such as UTC or Asia/Taipei", q.PeriodTimeZone)
	}
	return ""
}

// WireLen is the length of s as JSON carries it, quotes left out: an agent
// and the control plane measure the same text the same way, whatever
// escaping or invalid UTF-8 it holds.
func WireLen(s string) int {
	b, _ := json.Marshal(s)
	return len(b) - 2
}

// Check reports what is wrong with an agent's plugin report, or "".
func Check(plugins []Info) string {
	if len(plugins) > MaxPlugins {
		return fmt.Sprintf("At most %d plugins per node", MaxPlugins)
	}
	seen := map[string]bool{}
	for _, pl := range plugins {
		if !nameRE.MatchString(pl.Name) || seen[pl.Name] {
			return fmt.Sprintf("Plugin name %q is not a unique name of a-z, 0-9 and -", pl.Name)
		}
		seen[pl.Name] = true
		if len(pl.Operations) > MaxOperations {
			return fmt.Sprintf("Plugin %s declares more than %d operations", pl.Name, MaxOperations)
		}
		if WireLen(pl.Version) > MaxText || WireLen(pl.Reason) > MaxText {
			return fmt.Sprintf("Plugin %s reports a version or reason over %d bytes", pl.Name, MaxText)
		}
		if len(pl.Quota) > MaxKinds || len(pl.Objects) > MaxKinds {
			return fmt.Sprintf("Plugin %s declares more than %d quota dimensions or object kinds", pl.Name, MaxKinds)
		}
		for _, q := range pl.Quota {
			if !dimensionRE.MatchString(q.Name) || !finite(q.DefaultLimit) || WireLen(q.Unit) > 16 {
				return fmt.Sprintf("Plugin %s quota dimension %q needs a name of a-z, 0-9 and _, a finite limit of 0 or more and a short unit", pl.Name, q.Name)
			}
			if msg := checkPeriod(q); msg != "" {
				return fmt.Sprintf("Plugin %s quota dimension %s: %s", pl.Name, q.Name, msg)
			}
		}
		for _, k := range pl.Objects {
			if !nameRE.MatchString(k.Name) || len(k.Charges) > MaxKinds || len(k.Holds) > len(Holds) {
				return fmt.Sprintf("Plugin %s object kind %q needs a name of a-z, 0-9 and - and at most %d charges", pl.Name, k.Name, MaxKinds)
			}
			for _, c := range k.Charges {
				if !dimensionRE.MatchString(c.Dimension) || !finite(c.Amount) || WireLen(c.Per) > 16 {
					return fmt.Sprintf("Plugin %s object kind %s charges %q with an amount that is not finite and 0 or more", pl.Name, k.Name, c.Dimension)
				}
			}
			if k.Schedule != nil && WireLen(k.Schedule.Operation) > 32 {
				return fmt.Sprintf("Plugin %s object kind %s schedules an operation name over 32 bytes", pl.Name, k.Name)
			}
			for _, h := range k.Holds {
				if WireLen(h) > 16 {
					return fmt.Sprintf("Plugin %s object kind %s names a hold over 16 bytes", pl.Name, k.Name)
				}
			}
		}
		for _, op := range pl.Operations {
			if WireLen(op.ObjectKind) > 32 || WireLen(op.ObjectEffect) > 16 || WireLen(op.ObjectParam) > 32 {
				return fmt.Sprintf("Plugin %s operation %s names an object kind, effect or parameter too long", pl.Name, op.Name)
			}
			if op.Toolset != "" && !nameRE.MatchString(op.Toolset) {
				return fmt.Sprintf("Plugin %s operation %s names toolset %q, not of a-z, 0-9 and -", pl.Name, op.Name, op.Toolset)
			}
			if WireLen(op.Description) > MaxText {
				return fmt.Sprintf("Plugin %s operation %s has a description over %d bytes", pl.Name, op.Name, MaxText)
			}
			var schema map[string]any
			wire, err := json.Marshal(op.Params)
			if !nameRE.MatchString(op.Name) || err != nil || len(wire) > MaxSchema || json.Unmarshal(op.Params, &schema) != nil {
				return fmt.Sprintf("Plugin %s operation %q needs a name of a-z, 0-9 and - and a JSON object schema", pl.Name, op.Name)
			}
		}
	}
	if b, _ := json.Marshal(plugins); len(b) > MaxReport {
		return fmt.Sprintf("The plugin report is over %d bytes", MaxReport)
	}
	return ""
}

// OperationSpec is a digest of what carrel does around an operation: its
// object declaration (the kind with its charges, holds and disk, the
// effect, the parameter and the plugin's dimensions) and whether it stops
// the guest or rewinds its disk; "" for an operation with none of these.
// The control plane sends the one it acted by with the start, and the agent
// starts only a plugin that declares the same now.
func OperationSpec(pl Info, op Operation) string {
	if op.ObjectKind == "" && op.ObjectEffect == "" && op.ObjectParam == "" && !op.Stopped && !op.Rewinds {
		return ""
	}
	k, _ := pl.Kind(op.ObjectKind)
	// A schedule and per_site (#2041) say when carrel starts a run and where
	// it counts, not what the run does. Left out, the digest is the same on
	// an agent and a control plane of which only one knows the fields.
	k.Schedule = nil
	quota := make([]Quota, len(pl.Quota))
	for i, q := range pl.Quota {
		q.PerSite = false
		quota[i] = q
	}
	if pl.Quota == nil {
		quota = nil
	}
	v := sha256.Sum256(value.Encoded(value.D{"op": []string{op.ObjectKind, op.ObjectEffect, op.ObjectParam}, "kind": k,
		"quota": quota, "stopped": op.Stopped, "rewinds": op.Rewinds}))
	return hex.EncodeToString(v[:])
}

// MaxUsageQueries bounds the objects one usage call asks a plugin about.
const MaxUsageQueries = 1024

// UsageQuery names one object a usage call asks about: the record the
// create reserved and the idempotency key of that create (#1698).
type UsageQuery struct {
	Reservation    string `json:"reservation"`
	IdempotencyKey string `json:"idempotency_key"`
}

// ObjectUsage is what a plugin reports one object uses now.
type ObjectUsage struct {
	UsageQuery
	Amount map[string]float64 `json:"amount,omitempty"`
	Final  bool               `json:"final,omitempty"`
	// Outcome is how a final object's work ended: one of usageOutcomes, or
	// empty.
	Outcome string `json:"outcome,omitempty"`
	// Fields are short facts for the object's owner (CheckObjectFields).
	Fields map[string]string `json:"fields,omitempty"`
}

// MaxObjectFields and maxFieldValue bound what a usage report may show of an
// object.
const (
	MaxObjectFields = 8
	maxFieldValue   = 200
)

var objectFieldKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// CheckObjectFields returns the fields a plugin reported, or nil when there
// are none or they break the contract: at most MaxObjectFields, lower snake
// case keys and short printable values. Bad fields drop, the report stays.
func CheckObjectFields(fields map[string]string) map[string]string {
	if len(fields) == 0 || len(fields) > MaxObjectFields {
		return nil
	}
	for k, v := range fields {
		if !objectFieldKey.MatchString(k) || len(v) > maxFieldValue || !utf8.ValidString(v) ||
			strings.ContainsFunc(v, unicode.IsControl) {
			return nil
		}
	}
	return maps.Clone(fields)
}

// usageOutcomes are the outcomes a final report may carry.
var usageOutcomes = []string{"succeeded", "failed", "cancelled"}

// CheckObjectUsage keeps a plugin's report of one object when every amount
// is finite and 0 or more under a dimension name carrel accepts, and there
// are at most MaxKinds of them. An outcome counts only with final, and only
// one of usageOutcomes: another fails the report.
func CheckObjectUsage(q UsageQuery, amount map[string]float64, final bool, outcome string) (ObjectUsage, bool) {
	if len(amount) > MaxKinds || (outcome != "" && !slices.Contains(usageOutcomes, outcome)) {
		return ObjectUsage{}, false
	}
	out := ObjectUsage{UsageQuery: q, Final: final}
	if final {
		out.Outcome = outcome
	}
	for d, v := range amount {
		if !dimensionRE.MatchString(d) || !finite(v) {
			return ObjectUsage{}, false
		}
		if out.Amount == nil {
			out.Amount = map[string]float64{}
		}
		out.Amount[d] = math.Round(v*100) / 100
	}
	return out, true
}

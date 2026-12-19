package carrel

import "github.com/zyx-tw/carrel/internal/pluginreport"

// Plugins (#564): services on unix sockets on each node, speaking the
// protocol in github.com/zyx-tw/carrel-plugins/spec/v1. carrel-agent describes and probes them and
// reports them in every claim; the control plane keeps the latest report
// per node and relays operations to them as jobs with op "plugin" (#660).
// The report itself lives in internal/pluginreport, which the agent imports
// without building the control plane in (#2039); these are its names here.

type (
	PluginInfo       = pluginreport.Info
	PluginOperation  = pluginreport.Operation
	PluginQuota      = pluginreport.Quota
	PluginCharge     = pluginreport.Charge
	PluginObjectKind = pluginreport.ObjectKind
	PluginSchedule   = pluginreport.Schedule
	ActionOutput     = pluginreport.ActionOutput
	UsageQuery       = pluginreport.UsageQuery
	ObjectUsage      = pluginreport.ObjectUsage
)

var (
	PluginContracts = pluginreport.Contracts
	PluginPeriods   = pluginreport.Periods
)

const (
	PluginUsageContract = pluginreport.UsageContract
	MaxPlugins          = pluginreport.MaxPlugins
	MaxPluginOperations = pluginreport.MaxOperations
	MaxPluginKinds      = pluginreport.MaxKinds
	MaxPluginSchema     = pluginreport.MaxSchema
	MaxOutputColumns    = pluginreport.MaxOutputColumns
	MaxPluginText       = pluginreport.MaxText
	MaxPluginReport     = pluginreport.MaxReport
	MaxQuotaTitle       = pluginreport.MaxQuotaTitle
	MaxUsageQueries     = pluginreport.MaxUsageQueries
	MaxObjectFields     = pluginreport.MaxObjectFields
)

func CheckQuotaTitle(s string) string          { return pluginreport.CheckQuotaTitle(s) }
func PluginName(s string) bool                 { return pluginreport.Name(s) }
func WireLen(s string) int                     { return pluginreport.WireLen(s) }
func CheckPlugins(plugins []PluginInfo) string { return pluginreport.Check(plugins) }
func CheckObjectFields(f map[string]string) map[string]string {
	return pluginreport.CheckObjectFields(f)
}
func CheckObjectUsage(q UsageQuery, amount map[string]float64, final bool, outcome string) (ObjectUsage, bool) {
	return pluginreport.CheckObjectUsage(q, amount, final, outcome)
}

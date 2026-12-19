package carrel

// skill_list and skill_get serve the embedded skills (PLAN 4.5.2, #851). Both
// only read. Config.SkillsHidden removes names from both, so a bench can hide
// a skill for its control arm.

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/zyx-tw/carrel/skills"
)

// visibleSkills is every embedded skill not hidden by the configuration.
func (e *Execution) visibleSkills() []skills.Skill {
	all, err := skills.List()
	if err != nil {
		failSaying("internal", "", "skills are unavailable: {error}", D{"error": err.Error()})
	}
	hidden := map[string]bool{}
	for _, n := range e.P.Config.SkillsHidden {
		hidden[n] = true
	}
	plugins := e.P.pluginTools()
	out := []skills.Skill{}
	for _, s := range all {
		if !hidden[s.Name] && skillToolsHere(s, plugins) {
			out = append(out, s)
		}
	}
	return out
}

// skillToolsHere: a skill whose tools this site does not have, such as one
// for a plugin it does not run, is not offered.
func skillToolsHere(s skills.Skill, plugins map[string]*pluginTool) bool {
	for _, t := range s.RequiresTools {
		if !coreTools[t] && plugins[t] == nil {
			return false
		}
	}
	return true
}

func (e *Execution) skillsList() D {
	list := []D{}
	for _, s := range e.visibleSkills() {
		list = append(list, D{"name": s.Name, "description": s.Description, "version": s.Version})
	}
	return D{"skills": list}
}

func (e *Execution) skillGet(name string) D {
	names := []string{}
	for _, s := range e.visibleSkills() {
		if s.Name == name {
			return D{"skill": D{"name": s.Name, "description": s.Description, "version": s.Version, "requires_tools": s.RequiresTools, "verified": s.Verified, "body": s.Body}}
		}
		names = append(names, s.Name)
	}
	sort.Strings(names)
	failSaying("not_found", "skill", "Unknown skill {skill}. Valid names: {names}", D{"skill": name, "names": strings.Join(names, ", ")})
	return nil
}

// skillErrorWindow is how many of a session's next calls count against a
// skill read: the same 20 calls PLAN 4.6 attaches to an issue.
const skillErrorWindow = 20

// skillUsage is the skills section of tenant_list: per skill and version,
// how often it was read, and how many error results followed in the same
// session within the next skillErrorWindow calls. The audit log has no session
// id, so a caller (the actor) stands for its session.
func (e *Execution) skillUsage() []D {
	type key struct{ name, version string }
	type count struct{ reads, errors int }
	counts := map[key]*count{}
	byActor := map[string][]D{}
	for _, r := range e.S.Rows("SELECT actor,tool,args,outcome FROM audit ORDER BY id") {
		byActor[str(r["actor"])] = append(byActor[str(r["actor"])], r)
	}
	for _, calls := range byActor {
		for i, c := range calls {
			if c["tool"] != "skill_get" || c["outcome"] != "ok" {
				continue
			}
			var args D
			_ = json.Unmarshal([]byte(str(c["args"])), &args)
			name := str(args["skill"])
			if name == "" {
				name = str(args["name"]) // rows written before the rename
			}
			k := key{name, str(args["skill_version"])}
			if counts[k] == nil {
				counts[k] = &count{}
			}
			counts[k].reads++
			for _, next := range calls[i+1 : min(i+1+skillErrorWindow, len(calls))] {
				if o := str(next["outcome"]); o != "ok" && o != "queued" {
					counts[k].errors++
				}
			}
		}
	}
	out := []D{}
	for k, c := range counts {
		out = append(out, D{"name": k.name, "version": k.version, "reads": c.reads, "errors_after": c.errors})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i]["name"] != out[j]["name"] {
			return str(out[i]["name"]) < str(out[j]["name"])
		}
		return str(out[i]["version"]) < str(out[j]["version"])
	})
	return out
}

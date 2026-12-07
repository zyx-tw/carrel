package carrel

// Labels are the caller's own marks on a machine (#1476): an orchestrator
// finds the machines it made after a restart with machine_list labels.
// Carrel stores them and reads them for nothing else; they are separate from
// the Proxmox tags node-agent sets.

// hasLabels is true when machine m carries every label in want.
func hasLabels(m, want D) bool {
	have := obj(m["labels"])
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// LabelMachine replaces a machine's labels. It touches only the record. An
// operation on the machine writes its own copy of the record back, so it is
// refused while one runs, as machine_rename is.
func (e *Execution) LabelMachine(a, t D) D {
	n := integer(t["n"])
	labels := obj(a["labels"])
	var out D
	e.Transaction(func(tx *Execution) {
		m := tx.Machine(t, a["machine"])
		if tx.machineBusy(n, m) {
			fail("conflict", "An operation on this machine is queued or running; label it once that has finished", D{"recovery": "resolve_prerequisite"})
		}
		if len(labels) == 0 {
			delete(m, "labels")
		} else {
			m["labels"] = labels
		}
		tx.S.Put("machines", m["vmid"], n, m)
		out = D{"machine": tx.PublicMachine(m, tx.ports(n))}
	})
	return out
}

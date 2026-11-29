// SPDX-License-Identifier: Apache-2.0
package eval

import (
	"strings"
	"testing"
)

// Regression: --instance must match IDs exactly as generated from the frozen
// dataset (the CLI default --limit window once cut these out).
func TestSelectRealDatasetRegression(t *testing.T) {
	d, err := Load("/home/haoliang26/.cache/opencodereview/eval/datasets/v2.json", LoadOptions{PositiveOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("loaded %d instances", len(d.Instances))
	id := "astral-sh__uv-pr12941@61b521f"
	found := false
	for _, inst := range d.Instances {
		if strings.Contains(inst.ID, "pr12941") {
			t.Logf("dataset id = %q (len %d)", inst.ID, len(inst.ID))
			if inst.ID == id {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("no instance matches %q (len %d)", id, len(id))
	}
	unknown := d.Select([]string{id})
	t.Logf("unknown = %v, remaining = %d", unknown, len(d.Instances))
	if len(unknown) != 0 {
		t.Errorf("select failed: unknown=%v", unknown)
	}
	if len(d.Instances) != 1 {
		t.Errorf("instances after select = %d, want 1", len(d.Instances))
	}
}

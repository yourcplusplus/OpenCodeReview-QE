// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"strings"

	"github.com/alibaba/open-code-review/internal/memory"
	"github.com/alibaba/open-code-review/internal/model"
)

// NegativeEcho quantifies how often a reviewer repeats comments that AACR's
// experts explicitly rejected (AACR v1 label=0). A good reviewer should not
// echo rejected findings; the echo rate is a quality signal that needs no
// matching against positives and no LLM judge.
type NegativeEcho struct {
	Negatives  int               `json:"negatives"`
	Echoed     int               `json:"echoed"`
	ByContent  int               `json:"echo_by_content"`
	ByLocation int               `json:"echo_by_location"`
	EchoRate   float64           `json:"echo_rate"`
	PerRun     []NegativeEchoRun `json:"per_run,omitempty"`
}

// NegativeEchoRun is the per-PR echo breakdown.
type NegativeEchoRun struct {
	InstanceID  string `json:"instance_id"`
	Predictions int    `json:"predictions"`
	Echoed      int    `json:"echoed"`
}

// NegativeSet is the pool of expert-rejected comments, fingerprinted on both
// channels (exact content and location window).
type NegativeSet struct {
	ContentKeys map[string]struct{}
	Locations   []model.LlmComment
}

// LoadNegatives loads an AACR dataset file and keeps only the label=0
// (expert-rejected) records as a fingerprint pool.
func LoadNegatives(path string) (*NegativeSet, int, error) {
	dataset, err := Load(path, LoadOptions{NegativeOnly: true})
	if err != nil {
		return nil, 0, err
	}
	set := &NegativeSet{ContentKeys: make(map[string]struct{})}
	negatives := 0
	for _, inst := range dataset.Instances {
		for _, ref := range inst.Comments {
			if ref.Content == "" {
				continue
			}
			negatives++
			set.ContentKeys[memory.KeyIssueFingerprint("", ref.Content)] = struct{}{}
			set.Locations = append(set.Locations, model.LlmComment{
				Path:      ref.Path,
				Content:   ref.Content,
				Category:  ref.Category,
				StartLine: ref.StartLine,
				EndLine:   ref.EndLine,
			})
		}
	}
	return set, negatives, nil
}

// Echo counts predictions that repeat a rejected finding, by channel: exact
// content fingerprint (high confidence) or location window (the reworded
// repeat).
func (n *NegativeSet) Echo(predictions []model.LlmComment, lineTolerance int) (echoed, byContent, byLocation int) {
	for _, prediction := range predictions {
		if strings.TrimSpace(prediction.Content) == "" {
			continue
		}
		if _, hit := n.ContentKeys[memory.KeyIssueFingerprint("", prediction.Content)]; hit {
			echoed++
			byContent++
			continue
		}
		if n.locationEcho(prediction, lineTolerance) {
			echoed++
			byLocation++
		}
	}
	return echoed, byContent, byLocation
}

func (n *NegativeSet) locationEcho(prediction model.LlmComment, lineTolerance int) bool {
	for _, negative := range n.Locations {
		if negative.Path != prediction.Path {
			continue
		}
		if CanonicalCategory(negative.Category) != CanonicalCategory(prediction.Category) {
			continue
		}
		if prediction.StartLine >= negative.StartLine-lineTolerance && prediction.StartLine <= negative.EndLine+lineTolerance {
			return true
		}
	}
	return false
}

// ScoreNegatives walks a report's runs and computes the echo metrics. Runs
// whose instance ids are absent from the negative pool's source dataset are
// still scored — negatives are global fingerprints, not per-instance.
func (n *NegativeSet) ScoreNegatives(runs []ReviewRun, lineTolerance int) *NegativeEcho {
	echo := &NegativeEcho{Negatives: len(n.Locations)}
	for _, run := range runs {
		echoed, byContent, byLocation := n.Echo(run.Predictions, lineTolerance)
		echo.Echoed += echoed
		echo.ByContent += byContent
		echo.ByLocation += byLocation
		echo.PerRun = append(echo.PerRun, NegativeEchoRun{
			InstanceID:  run.InstanceID,
			Predictions: len(run.Predictions),
			Echoed:      echoed,
		})
	}
	if echo.PredictionsTotal(runs) > 0 {
		echo.EchoRate = roundFloat(float64(echo.Echoed)/float64(echo.PredictionsTotal(runs)), 4)
	}
	return echo
}

// PredictionsTotal sums predictions across runs.
func (e *NegativeEcho) PredictionsTotal(runs []ReviewRun) int {
	total := 0
	for _, run := range runs {
		total += len(run.Predictions)
	}
	return total
}

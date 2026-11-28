// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

// scoreCounts is the shared numerator/denominator set used by the aggregate and
// per-language/per-category breakdowns.
type scoreCounts struct {
	predictions int
	references  int
	matched     int
}

func (c *scoreCounts) add(predictions, references, matched int) {
	c.predictions += predictions
	c.references += references
	c.matched += matched
}

func (c scoreCounts) score() Score {
	precision := ratio(c.matched, c.predictions)
	recall := ratio(c.matched, c.references)
	return Score{
		Precision:   precision,
		Recall:      recall,
		F1:          f1(precision, recall),
		Predictions: c.predictions,
		References:  c.references,
		Matched:     c.matched,
	}
}

// applyScores matches every run against its dataset instance and fills the
// aggregate metrics plus the language/category breakdowns. It returns the
// failure taxonomy that belongs in the report.
func applyScores(metrics *Metrics, dataset *Dataset, runs []ReviewRun) Failures {
	var failures Failures
	if metrics == nil || dataset == nil || len(runs) == 0 {
		return failures
	}
	if metrics.ByLanguage == nil {
		metrics.ByLanguage = make(map[string]Score)
	}
	if metrics.ByCategory == nil {
		metrics.ByCategory = make(map[string]Score)
	}

	instances := make(map[string]Instance, len(dataset.Instances))
	for _, instance := range dataset.Instances {
		instances[instance.ID] = instance
	}

	var total scoreCounts
	byLanguage := make(map[string]*scoreCounts)
	byCategory := make(map[string]*scoreCounts)
	scored := false

	for _, run := range runs {
		instance, ok := instances[run.InstanceID]
		if !ok {
			continue
		}
		scored = true
		result := Match(run.Predictions, instance.Comments)
		for _, pair := range result.Matches {
			if pair.Distance == 0 {
				metrics.LineDistance.Exact++
			} else {
				metrics.LineDistance.Within3++
			}
		}
		counts := scoreCounts{
			predictions: len(run.Predictions),
			references:  len(instance.Comments),
			matched:     len(result.Matches),
		}
		total.add(counts.predictions, counts.references, counts.matched)

		language := instance.Language
		if language == "" {
			language = "unknown"
		}
		addCounts(byLanguage, language, counts)

		runCategories := make(map[string]*scoreCounts)
		for _, ref := range instance.Comments {
			counter(runCategories, categoryKey(ref.Category)).references++
		}
		for _, prediction := range run.Predictions {
			counter(runCategories, categoryKey(prediction.Category)).predictions++
		}
		for _, pair := range result.Matches {
			counter(runCategories, categoryKey(instance.Comments[pair.Reference].Category)).matched++
		}
		for category, categoryCounts := range runCategories {
			addCounts(byCategory, category, *categoryCounts)
		}

		failures.Mislocated += result.Failures.Mislocated
		failures.WrongCategory += result.Failures.WrongCategory
		failures.Missed += result.Failures.Missed
		failures.FalsePositive += result.Failures.FalsePositive
	}
	if !scored {
		return failures
	}

	metrics.Scored = true
	metrics.Predictions = total.predictions
	metrics.References = total.references
	metrics.Matched = total.matched
	metrics.Precision = ratio(total.matched, total.predictions)
	metrics.Recall = ratio(total.matched, total.references)
	metrics.F1 = f1(metrics.Precision, metrics.Recall)
	for language, counts := range byLanguage {
		metrics.ByLanguage[language] = counts.score()
	}
	for category, counts := range byCategory {
		metrics.ByCategory[category] = counts.score()
	}
	return failures
}

func addCounts(target map[string]*scoreCounts, key string, counts scoreCounts) {
	counter(target, key).add(counts.predictions, counts.references, counts.matched)
}

func counter(target map[string]*scoreCounts, key string) *scoreCounts {
	counts, ok := target[key]
	if !ok {
		counts = &scoreCounts{}
		target[key] = counts
	}
	return counts
}

func categoryKey(raw string) string {
	key := CanonicalCategory(raw)
	if key == "" {
		return "unknown"
	}
	return key
}

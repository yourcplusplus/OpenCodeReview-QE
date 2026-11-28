// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"slices"
	"strings"

	"github.com/alibaba/open-code-review/internal/model"
)

// LineTolerance is the allowed drift between a prediction's start line and the
// reference interval.
const LineTolerance = 3

// MatchPair is one accepted prediction/reference pair. Indices point into the
// slices passed to Match.
type MatchPair struct {
	Prediction int `json:"prediction"`
	Reference  int `json:"reference"`
	Distance   int `json:"distance"`
}

// MatchResult is the deterministic one-to-one matching result for one PR.
type MatchResult struct {
	Matches              []MatchPair `json:"matches"`
	UnmatchedPredictions []int       `json:"unmatched_predictions"`
	UnmatchedReferences  []int       `json:"unmatched_references"`
	Precision            float64     `json:"precision"`
	Recall               float64     `json:"recall"`
	F1                   float64     `json:"f1"`
	Failures             Failures    `json:"failures"`
}

// CanonicalCategory maps OCR and AACR category vocabularies onto the four
// families used for matching and reporting. Empty input stays empty.
func CanonicalCategory(raw string) string {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	normalized = strings.NewReplacer("_", " ", "-", " ").Replace(normalized)
	normalized = strings.Join(strings.Fields(normalized), " ")
	switch normalized {
	case "code defect", "code defects", "bug", "bugs", "defect", "correctness":
		return "bug"
	case "security vulnerability", "security vulnerabilities", "security":
		return "security"
	case "performance", "perf":
		return "performance"
	case "maintainability and readability", "maintainability", "readability",
		"style", "test", "testing", "documentation", "docs", "other":
		return "maintainability"
	default:
		return normalized
	}
}

// CategoryMatches reports whether a prediction category is compatible with a
// reference category.
func CategoryMatches(prediction, reference string) bool {
	return CanonicalCategory(prediction) == CanonicalCategory(reference)
}

type matchCandidate struct {
	prediction int
	reference  int
	distance   int
}

// Match applies the AACR-Bench matching policy: exact path, prediction start
// line inside the reference interval expanded by LineTolerance, compatible
// category, and greedy one-to-one assignment by line distance.
func Match(predictions []model.LlmComment, references []ReferenceComment) MatchResult {
	result := MatchResult{
		Matches:              make([]MatchPair, 0, min(len(predictions), len(references))),
		UnmatchedPredictions: make([]int, 0),
		UnmatchedReferences:  make([]int, 0),
	}
	candidates := make([]matchCandidate, 0)
	for pi, prediction := range predictions {
		if strings.TrimSpace(prediction.Path) == "" || prediction.StartLine <= 0 {
			continue
		}
		for ri, reference := range references {
			if prediction.Path != reference.Path {
				continue
			}
			if !CategoryMatches(prediction.Category, reference.Category) {
				continue
			}
			distance, ok := lineDistance(prediction.StartLine, reference.StartLine, reference.EndLine)
			if !ok {
				continue
			}
			candidates = append(candidates, matchCandidate{
				prediction: pi,
				reference:  ri,
				distance:   distance,
			})
		}
	}
	slices.SortFunc(candidates, func(a, b matchCandidate) int {
		if a.distance != b.distance {
			return a.distance - b.distance
		}
		if a.prediction != b.prediction {
			return a.prediction - b.prediction
		}
		return a.reference - b.reference
	})

	usedPredictions := make([]bool, len(predictions))
	usedReferences := make([]bool, len(references))
	for _, candidate := range candidates {
		if usedPredictions[candidate.prediction] || usedReferences[candidate.reference] {
			continue
		}
		usedPredictions[candidate.prediction] = true
		usedReferences[candidate.reference] = true
		result.Matches = append(result.Matches, MatchPair{
			Prediction: candidate.prediction,
			Reference:  candidate.reference,
			Distance:   candidate.distance,
		})
	}
	for pi := range predictions {
		if !usedPredictions[pi] {
			result.UnmatchedPredictions = append(result.UnmatchedPredictions, pi)
		}
	}
	for ri := range references {
		if !usedReferences[ri] {
			result.UnmatchedReferences = append(result.UnmatchedReferences, ri)
		}
	}

	result.Precision = ratio(len(result.Matches), len(predictions))
	result.Recall = ratio(len(result.Matches), len(references))
	result.F1 = f1(result.Precision, result.Recall)
	result.Failures = classifyFailures(predictions, references, result)
	return result
}

func lineDistance(predictionStart, referenceStart, referenceEnd int) (int, bool) {
	if predictionStart <= 0 {
		return 0, false
	}
	low := max(1, referenceStart-LineTolerance)
	high := referenceEnd + LineTolerance
	if predictionStart < low || predictionStart > high {
		return 0, false
	}
	if predictionStart < referenceStart {
		return referenceStart - predictionStart, true
	}
	if predictionStart > referenceEnd {
		return predictionStart - referenceEnd, true
	}
	return 0, true
}

func classifyFailures(predictions []model.LlmComment, references []ReferenceComment, result MatchResult) Failures {
	failures := Failures{Missed: len(result.UnmatchedReferences)}
	for _, pi := range result.UnmatchedPredictions {
		prediction := predictions[pi]
		wrongCategory := false
		mislocated := false
		for _, ri := range result.UnmatchedReferences {
			reference := references[ri]
			if prediction.Path != reference.Path {
				continue
			}
			_, inRange := lineDistance(prediction.StartLine, reference.StartLine, reference.EndLine)
			if inRange && !CategoryMatches(prediction.Category, reference.Category) {
				wrongCategory = true
			}
			if !inRange && CategoryMatches(prediction.Category, reference.Category) {
				mislocated = true
			}
		}
		switch {
		case wrongCategory:
			failures.WrongCategory++
		case mislocated:
			failures.Mislocated++
		default:
			failures.FalsePositive++
		}
	}
	return failures
}

func ratio(numerator, denominator int) float64 {
	if denominator == 0 {
		return 0
	}
	return roundFloat(float64(numerator)/float64(denominator), 4)
}

func f1(precision, recall float64) float64 {
	if precision+recall == 0 {
		return 0
	}
	return roundFloat(2*precision*recall/(precision+recall), 4)
}

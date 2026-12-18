package control

import (
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalCriteria(a, b []domain.AcceptanceCriterion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].CriterionID != b[i].CriterionID || a[i].Text != b[i].Text || a[i].VerifiedBy != b[i].VerifiedBy {
			return false
		}
	}
	return true
}

func equalRoots(a, b []domain.WorkspaceRoot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].RepoID != b[i].RepoID || a[i].PathPrefix != b[i].PathPrefix || a[i].BaseRef != b[i].BaseRef || a[i].Role != b[i].Role || a[i].Purpose != b[i].Purpose {
			return false
		}
	}
	return true
}

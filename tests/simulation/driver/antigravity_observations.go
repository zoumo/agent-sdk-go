package main

import (
	"encoding/json"
	"io"
)

func writeAntigravityChecks(out io.Writer, checks ...string) error {
	return json.NewEncoder(out).Encode(struct {
		Checks []string `json:"behaviorChecks"`
	}{Checks: checks})
}

// Package behavior writes validated Pi business observations to the SDK evidence stream.
package behavior

import "encoding/json"

const ObservationType = "pi.behavior.assertion"

type Observation struct {
	Type   string `json:"type"`
	ID     string `json:"assertion"`
	Detail string `json:"detail"`
}

// Record is called only after the SDK checked the corresponding observation.
func Record(output *json.Encoder, id, detail string) error {
	return output.Encode(Observation{Type: ObservationType, ID: id, Detail: detail})
}

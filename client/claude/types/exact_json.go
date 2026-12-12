// SPDX-License-Identifier: Apache-2.0
package types

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/client/internal/strictjson"
)

// unmarshalExact decodes only exact native member names. Unknown casing remains
// in the caller's original Raw, and cannot overwrite a known typed field.
func unmarshalExact(data []byte, dst any, omit ...string) error {
	// Validate unique names and Unicode without allocating decoder tokens.
	// Keep the original diagnostics on malformed input.
	if !jsontext.Value(data).IsValid() {
		if err := strictjson.Validate(data); err != nil {
			return err
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("expected JSON object")
	}
	value := reflect.ValueOf(dst).Elem()
	typ := value.Type()
	for i := range typ.NumField() {
		key := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if key == "" || key == "-" || slices.Contains(omit, key) {
			continue
		}
		if raw, ok := fields[key]; ok {
			if err := json.Unmarshal(raw, value.Field(i).Addr().Interface()); err != nil {
				return err
			}
		}
	}
	return nil
}

// SPDX-License-Identifier: Apache-2.0

// Package strictjson validates native JSON syntax before typed decoding.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// Validate checks a single JSON value for duplicate object members and Unicode
// sequences that encoding/json would silently normalize.
func Validate(data []byte) error {
	if !json.Valid(data) {
		return errors.New("protocol: invalid JSON")
	}
	if !utf8.Valid(data) {
		return errors.New("protocol: invalid UTF-8 in JSON")
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '"' {
			continue
		}
		for i++; i < len(data) && data[i] != '"'; i++ {
			if data[i] != '\\' {
				continue
			}
			i++
			if data[i] != 'u' {
				continue
			}
			code := hexQuad(data[i+1 : i+5])
			i += 4
			if code >= 0xD800 && code <= 0xDBFF {
				if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
					return errors.New("protocol: unpaired Unicode surrogate in JSON")
				}
				low := hexQuad(data[i+3 : i+7])
				if low < 0xDC00 || low > 0xDFFF {
					return errors.New("protocol: unpaired Unicode surrogate in JSON")
				}
				i += 6
			} else if code >= 0xDC00 && code <= 0xDFFF {
				return errors.New("protocol: unpaired Unicode surrogate in JSON")
			}
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return validateUniqueMembers(decoder)
}

func hexQuad(data []byte) uint16 {
	var value uint16
	for _, b := range data {
		value <<= 4
		switch {
		case b >= '0' && b <= '9':
			value += uint16(b - '0')
		case b >= 'a' && b <= 'f':
			value += uint16(b - 'a' + 10)
		case b >= 'A' && b <= 'F':
			value += uint16(b - 'A' + 10)
		}
	}
	return value
}

func validateUniqueMembers(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("protocol: invalid object member")
			}
			if seen[name] {
				return errors.New("protocol: duplicate JSON object member")
			}
			seen[name] = true
			if err := validateUniqueMembers(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
	case json.Delim('['):
		for decoder.More() {
			if err := validateUniqueMembers(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
	}
	return err
}

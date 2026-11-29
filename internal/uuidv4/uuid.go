// Package uuidv4 creates random RFC 4122 version 4 identifiers.
package uuidv4

import "github.com/google/uuid"

// New returns a random UUIDv4 string.
func New() (string, error) {
	value, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	return value.String(), nil
}

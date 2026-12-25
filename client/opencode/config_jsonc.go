package opencode

import (
	"bytes"
	"encoding/json"
)

func stripJSONC(data []byte) []byte {
	if json.Valid(data) {
		return data
	}
	clean := bytes.Clone(data)
	var quoted bool
	comma := -1
	commaAfterValue := false
	var previous byte
	for index := 0; index < len(clean); index++ {
		char := clean[index]
		if quoted {
			switch char {
			case '\\':
				index++
			case '"':
				quoted = false
			}
			continue
		}
		switch char {
		case '"':
			quoted = true
		case ' ', '\t', '\r', '\n':
			continue
		case '/':
			if index+1 < len(clean) {
				switch clean[index+1] {
				case '/':
					for index < len(clean) && clean[index] != '\n' {
						clean[index] = ' '
						index++
					}
					continue
				case '*':
					end := bytes.Index(clean[index+2:], []byte("*/"))
					if end < 0 {
						return nil
					}
					last := index + end + 3
					for ; index <= last; index++ {
						clean[index] = ' '
					}
					index--
					continue
				}
			}
		case ',', ']', '}':
			if char == ',' {
				comma, commaAfterValue = index, previous != 0 && !bytes.ContainsRune([]byte("[{,:"), rune(previous))
			} else if previous == ',' && commaAfterValue {
				clean[comma] = ' '
			}
		}
		previous = char
	}
	return clean
}

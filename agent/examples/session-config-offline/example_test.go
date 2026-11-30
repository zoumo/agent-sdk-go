package main

import "fmt"

func Example() {
	if err := run(); err != nil {
		fmt.Println(err)
	}
	// Output:
	// model id=model value="next/model" sent=true accepted=true
	// effort id=effort value="next/effort" sent=true accepted=true
}

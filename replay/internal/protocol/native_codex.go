package protocol

var codexNativeArguments = nativeArgumentSpec{
	bare: map[string]bool{"app-server": true},
	values: map[string]string{
		"--listen":  "stdio://",
		"--enable":  "mcp_2026_07_28",
		"--disable": "mcp_2026_07_28",
	},
}

package mcp

// Floo is a remote MCP server — no local launcher is needed. It runs
// production web apps built by agents (hosting, Postgres, auth, scheduled
// jobs and storage) and is managed through MCP. Authentication uses the
// user's Floo API key, supplied through the FLOO_KEY environment variable
// and sent as an Authorization bearer header.
// Docs: https://getfloo.com/docs/guides/mcp

const flooMCPURL = "https://api.getfloo.com/mcp"

// defaultFlooOverlayJSON is the mcpServers overlay (Claude Code schema)
// using Streamable HTTP transport with bearer auth.
var defaultFlooOverlayJSON = []byte("{\n  \"mcpServers\": {\n    \"floo\": {\n      \"type\": \"http\",\n      \"url\": \"" + flooMCPURL + "\",\n      \"headers\": {\n        \"Authorization\": \"Bearer ${FLOO_KEY}\"\n      }\n    }\n  }\n}\n")

// openCodeFlooOverlayJSON is the opencode.json overlay using the remote
// MCP format, mirroring openCodeContext7OverlayJSON.
var openCodeFlooOverlayJSON = []byte("{\n  \"mcp\": {\n    \"floo\": {\n      \"__replace__\": {\n        \"type\": \"remote\",\n        \"url\": \"" + flooMCPURL + "\",\n        \"enabled\": true,\n        \"headers\": {\n          \"Authorization\": \"Bearer ${FLOO_KEY}\"\n        }\n      }\n    }\n  }\n}\n")

// vsCodeFlooOverlayJSON is the VS Code mcp.json overlay using the "servers" key.
var vsCodeFlooOverlayJSON = []byte("{\n  \"servers\": {\n    \"floo\": {\n      \"type\": \"http\",\n      \"url\": \"" + flooMCPURL + "\",\n      \"headers\": {\n        \"Authorization\": \"Bearer ${FLOO_KEY}\"\n      }\n    }\n  }\n}\n")

// antigravityFlooOverlayJSON is the Antigravity mcp_config.json overlay,
// using serverUrl for the HTTP remote server.
var antigravityFlooOverlayJSON = []byte("{\n  \"mcpServers\": {\n    \"floo\": {\n      \"__replace__\": {\n        \"serverUrl\": \"" + flooMCPURL + "\",\n        \"headers\": {\n          \"Authorization\": \"Bearer ${FLOO_KEY}\"\n        }\n      }\n    }\n  }\n}\n")

// kimiFlooOverlayJSON follows Kimi's mcp.json format, using mcpServers
// plus an explicit http transport.
var kimiFlooOverlayJSON = []byte("{\n  \"mcpServers\": {\n    \"floo\": {\n      \"__replace__\": {\n        \"transport\": \"http\",\n        \"url\": \"" + flooMCPURL + "\",\n        \"headers\": {\n          \"Authorization\": \"Bearer ${FLOO_KEY}\"\n        }\n      }\n    }\n  }\n}\n")

func FlooMCPURL() string {
	return flooMCPURL
}

func DefaultFlooOverlayJSON() []byte {
	content := make([]byte, len(defaultFlooOverlayJSON))
	copy(content, defaultFlooOverlayJSON)
	return content
}

func OpenCodeFlooOverlayJSON() []byte {
	content := make([]byte, len(openCodeFlooOverlayJSON))
	copy(content, openCodeFlooOverlayJSON)
	return content
}

func VSCodeFlooOverlayJSON() []byte {
	content := make([]byte, len(vsCodeFlooOverlayJSON))
	copy(content, vsCodeFlooOverlayJSON)
	return content
}

func AntigravityFlooOverlayJSON() []byte {
	content := make([]byte, len(antigravityFlooOverlayJSON))
	copy(content, antigravityFlooOverlayJSON)
	return content
}

func KimiFlooOverlayJSON() []byte {
	content := make([]byte, len(kimiFlooOverlayJSON))
	copy(content, kimiFlooOverlayJSON)
	return content
}

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"unicode/utf8"
)

const (
	ExitSuccess = 0
	ExitError   = 1
)

const (
	ModeDecode = "decode"
	ModeDelete = "delete"
)

// MaxCodepoint is the highest valid Unicode scalar value.
const MaxCodepoint = 0x10FFFF

// Result is returned by execute().
type Result struct {
	File         string `json:"file"`
	Mode         string `json:"mode"`
	Replacements int    `json:"replacements"`
	BytesIn      int    `json:"bytes_in"`
	BytesOut     int    `json:"bytes_out"`
	Backup       string `json:"backup,omitempty"`
	DryRun       bool   `json:"dry_run,omitempty"`
	Status       string `json:"status"`
}

// ---------- MCP JSON-RPC types ----------

type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type JSONRPCResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Result  any    `json:"result,omitempty"`
	Error   *Error `json:"error,omitempty"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type InitializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	ServerInfo      ServerInfo   `json:"serverInfo"`
	Capabilities    Capabilities `json:"capabilities"`
}

type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Capabilities struct {
	Tools map[string]bool `json:"tools"`
}

type ToolsListResult struct {
	Tools []Tool `json:"tools"`
}

type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema InputSchema `json:"inputSchema"`
}

type InputSchema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties"`
	Required   []string            `json:"required"`
}

type Property struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Default     any    `json:"default,omitempty"`
}

type ToolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type ToolCallResult struct {
	Content []ContentItem `json:"content"`
}

type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ---------- main ----------

func main() {
	cliMode := flag.Bool("cli", false, "Run in CLI mode (default is MCP server mode)")
	flagFile := flag.String("file", "", "Absolute path to the file to process.")
	flagMode := flag.String("mode", ModeDecode, "decode = replace each escape with its character. delete = strip the sequence.")
	flagBackup := flag.Bool("backup", true, "Create a .bak backup before modifying.")
	flagNoBackup := flag.Bool("no-backup", false, "Skip .bak backup (overrides --backup).")
	flagDryRun := flag.Bool("dry-run", false, "Report what would change without writing.")
	flag.Parse()

	if *cliMode {
		backup := *flagBackup && !*flagNoBackup
		runCLI(*flagFile, *flagMode, backup, *flagDryRun)
		return
	}

	runMCPServer()
}

func runCLI(file, mode string, backup, dryRun bool) {
	if file == "" {
		fmt.Fprintln(os.Stderr, "Error: --file is required")
		flag.Usage()
		os.Exit(ExitError)
	}

	result, err := execute(file, mode, backup, dryRun)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(ExitError)
	}

	output, err := json.Marshal(result)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling result: %v\n", err)
		os.Exit(ExitError)
	}
	fmt.Println(string(output))
}

// ---------- MCP Server ----------

func runMCPServer() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		cancel()
	}()

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	lineChan := make(chan string)
	errChan := make(chan error, 1)

	go func() {
		for scanner.Scan() {
			lineChan <- scanner.Text()
		}
		if err := scanner.Err(); err != nil {
			errChan <- err
		}
		close(lineChan)
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case err := <-errChan:
			fmt.Fprintf(os.Stderr, "Scanner error: %v\n", err)
			return
		case line, ok := <-lineChan:
			if !ok {
				return
			}
			if line == "" {
				continue
			}
			var req JSONRPCRequest
			if err := json.Unmarshal([]byte(line), &req); err != nil {
				sendError(nil, -32700, "Parse error")
				continue
			}
			handleRequest(req)
		}
	}
}

func handleRequest(req JSONRPCRequest) {
	isNotification := req.ID == nil

	switch req.Method {
	case "initialize":
		handleInitialize(req)
	case "notifications/initialized":
		return
	case "tools/list":
		handleToolsList(req)
	case "tools/call":
		handleToolsCall(req)
	default:
		if isNotification {
			return
		}
		sendError(req.ID, -32601, "Method not found")
	}
}

func handleInitialize(req JSONRPCRequest) {
	result := InitializeResult{
		ProtocolVersion: "2024-11-05",
		ServerInfo: ServerInfo{
			Name:    "unicode-remover",
			Version: "1.0.0",
		},
		Capabilities: Capabilities{
			Tools: map[string]bool{"list": true, "call": true},
		},
	}
	sendResponse(req.ID, result)
}

func handleToolsList(req JSONRPCRequest) {
	result := ToolsListResult{
		Tools: []Tool{
			{
				Name:        "unicode_remove",
				Description: "Find literal Unicode escape sequences (\\uXXXX, \\UXXXXXXXX, \\u{XXXX}) in a file and either decode them to actual characters or strip them. Operates only on a file path so escape sequences are not lost to JSON-decoding before reaching disk.",
				InputSchema: InputSchema{
					Type: "object",
					Properties: map[string]Property{
						"file": {
							Type:        "string",
							Description: "Absolute path to the file to process.",
						},
						"mode": {
							Type:        "string",
							Description: "decode = replace each escape with its actual character. delete = strip the escape sequence entirely.",
							Default:     "decode",
						},
						"backup": {
							Type:        "boolean",
							Description: "Create a .bak backup before modifying.",
							Default:     true,
						},
						"dry_run": {
							Type:        "boolean",
							Description: "Report what would change without writing.",
							Default:     false,
						},
					},
					Required: []string{"file"},
				},
			},
		},
	}
	sendResponse(req.ID, result)
}

func handleToolsCall(req JSONRPCRequest) {
	var params ToolCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		sendError(req.ID, -32602, "Invalid params")
		return
	}

	if params.Name != "unicode_remove" {
		sendError(req.ID, -32602, fmt.Sprintf("Unknown tool: %s", params.Name))
		return
	}

	argFile, _ := params.Arguments["file"].(string)
	if argFile == "" {
		sendError(req.ID, -32602, "Missing or invalid 'file' parameter")
		return
	}

	argMode := ModeDecode
	if v, ok := params.Arguments["mode"].(string); ok && v != "" {
		argMode = v
	}

	argBackup := true
	if v, ok := params.Arguments["backup"].(bool); ok {
		argBackup = v
	}

	argDryRun := false
	if v, ok := params.Arguments["dry_run"].(bool); ok {
		argDryRun = v
	}

	result, err := execute(argFile, argMode, argBackup, argDryRun)
	if err != nil {
		sendError(req.ID, -32603, fmt.Sprintf("Execution failed: %v", err))
		return
	}

	jsonResult, err := json.Marshal(result)
	if err != nil {
		sendError(req.ID, -32603, "Failed to marshal result")
		return
	}

	callResult := ToolCallResult{
		Content: []ContentItem{
			{Type: "text", Text: string(jsonResult)},
		},
	}
	sendResponse(req.ID, callResult)
}

func sendResponse(id any, result any) {
	resp := JSONRPCResponse{JSONRPC: "2.0", ID: id, Result: result}
	data, err := json.Marshal(resp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to marshal response: %v\n", err)
		return
	}
	fmt.Println(string(data))
}

func sendError(id any, code int, message string) {
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &Error{Code: code, Message: message},
	}
	data, err := json.Marshal(resp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to marshal error: %v\n", err)
		return
	}
	fmt.Println(string(data))
}

// ---------- Core logic ----------

func execute(file, mode string, backup, dryRun bool) (*Result, error) {
	if file == "" {
		return nil, fmt.Errorf("file path is required")
	}
	if mode != ModeDecode && mode != ModeDelete {
		return nil, fmt.Errorf("invalid mode %q (want %q or %q)", mode, ModeDecode, ModeDelete)
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading file: %w", err)
	}

	out, count := transform(data, mode)

	result := &Result{
		File:         file,
		Mode:         mode,
		Replacements: count,
		BytesIn:      len(data),
		BytesOut:     len(out),
		DryRun:       dryRun,
	}

	if count == 0 {
		result.Status = "no_matches"
		return result, nil
	}

	if dryRun {
		result.Status = "would_modify"
		return result, nil
	}

	if backup {
		backupPath := file + ".bak"
		if err := os.WriteFile(backupPath, data, 0644); err != nil {
			return nil, fmt.Errorf("writing backup: %w", err)
		}
		result.Backup = backupPath
	}

	if err := writePreservingPerms(file, out); err != nil {
		return nil, err
	}

	result.Status = "modified"
	return result, nil
}

// transform scans data and returns the rewritten bytes plus a count of escape
// sequences handled. It recognizes \uXXXX, \UXXXXXXXX, and \u{X..} forms.
// Surrogate pairs (😀) are combined into one supplementary codepoint.
// Invalid or incomplete sequences are passed through unchanged.
func transform(data []byte, mode string) ([]byte, int) {
	out := make([]byte, 0, len(data))
	count := 0
	i := 0
	for i < len(data) {
		consumed, cp, ok := matchEscape(data, i)
		if !ok {
			out = append(out, data[i])
			i++
			continue
		}

		// High surrogate: try to combine with following low-surrogate escape.
		if cp >= 0xD800 && cp <= 0xDBFF {
			c2, cp2, ok2 := matchEscape(data, i+consumed)
			if ok2 && cp2 >= 0xDC00 && cp2 <= 0xDFFF {
				combined := 0x10000 + (cp-0xD800)*0x400 + (cp2 - 0xDC00)
				if mode == ModeDecode {
					out = utf8.AppendRune(out, rune(combined))
				}
				count++
				i += consumed + c2
				continue
			}
			// Lone high surrogate: leave bytes as-is.
			out = append(out, data[i:i+consumed]...)
			i += consumed
			continue
		}

		// Lone low surrogate: leave bytes as-is.
		if cp >= 0xDC00 && cp <= 0xDFFF {
			out = append(out, data[i:i+consumed]...)
			i += consumed
			continue
		}

		// Codepoint out of Unicode range: leave bytes as-is.
		if cp > MaxCodepoint {
			out = append(out, data[i:i+consumed]...)
			i += consumed
			continue
		}

		if mode == ModeDecode {
			out = utf8.AppendRune(out, rune(cp))
		}
		count++
		i += consumed
	}
	return out, count
}

// matchEscape attempts to recognize a Unicode escape starting at data[i].
// On success returns (bytesConsumed, codepoint, true). The codepoint may be
// in the surrogate range or out of Unicode range; the caller decides what to
// do with those.
func matchEscape(data []byte, i int) (int, uint32, bool) {
	if i+1 >= len(data) || data[i] != '\\' {
		return 0, 0, false
	}
	switch data[i+1] {
	case 'u':
		// \u{X..} (1-6 hex digits)
		if i+2 < len(data) && data[i+2] == '{' {
			end := i + 3
			for end < len(data) && end-(i+3) < 6 && isHex(data[end]) {
				end++
			}
			if end < len(data) && data[end] == '}' && end > i+3 {
				cp, ok := parseHex(data[i+3 : end])
				if ok {
					return (end - i) + 1, cp, true
				}
			}
			return 0, 0, false
		}
		// \uXXXX (exactly 4 hex digits)
		if i+6 <= len(data) && allHex(data[i+2:i+6]) {
			cp, ok := parseHex(data[i+2 : i+6])
			if ok {
				return 6, cp, true
			}
		}
	case 'U':
		// \UXXXXXXXX (exactly 8 hex digits)
		if i+10 <= len(data) && allHex(data[i+2:i+10]) {
			cp, ok := parseHex(data[i+2 : i+10])
			if ok {
				return 10, cp, true
			}
		}
	}
	return 0, 0, false
}

func isHex(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func allHex(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if !isHex(c) {
			return false
		}
	}
	return true
}

func parseHex(b []byte) (uint32, bool) {
	if len(b) == 0 || len(b) > 8 {
		return 0, false
	}
	var v uint32
	for _, c := range b {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint32(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= uint32(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}

func writePreservingPerms(path string, content []byte) error {
	perm := os.FileMode(0644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	if err := os.WriteFile(path, content, perm); err != nil {
		return fmt.Errorf("writing file: %w", err)
	}
	return nil
}

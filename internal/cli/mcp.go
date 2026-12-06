package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func newMCP(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve the project's MCP server on stdio, for an AI assistant",
		Long: "Connects an AI assistant (Claude Code, Cursor, VS Code, Codex...) to one project:\n" +
			"it can read and change the project, start runs and read their bugs, as the board does.\n" +
			"Passwords stay on the board. Add it to Claude Code with\n\n" +
			"  claude mcp add -s user boardingparty-<project> -- boardingparty mcp --context <context> -n <namespace>\n\n" +
			"The board's Project page shows the line for other assistants.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// stdin is the assistant's pipe: never ask, never guess a project.
			if g.namespace == "" {
				return errors.New("pass the project's namespace with -n (and --context for a kubeconfig context other than the current one)")
			}
			ctx := cmd.Context()
			cfg, err := loadRestConfig(g.kubeContext)
			if err != nil {
				return err
			}
			token, err := g.token(ctx, cfg, g.namespace)
			if err != nil {
				return fmt.Errorf("read the director's admin token in %s: %w", g.namespace, err)
			}
			connect := func(ctx context.Context) (string, func(), error) {
				return forward(ctx, cfg, g.namespace, directorSelector, adminPort)
			}
			return serveBridge(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), connect, token)
		},
	}
}

// maxMessage caps one JSON-RPC message, a project YAML among them.
const maxMessage = 8 << 20

// serveBridge carries newline-delimited JSON-RPC between in/out (an MCP
// client's stdio) and the director's /mcp, which answers each POST with
// JSON (or an event stream). connect opens the port-forward; a dropped one
// is reopened once per message.
func serveBridge(ctx context.Context, in io.Reader, out io.Writer, connect func(context.Context) (string, func(), error), token string) error {
	hc := &http.Client{Timeout: 10 * time.Minute}
	base, stop := "", func() {}
	defer func() { stop() }()
	version := ""
	rd := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := readLine(rd)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(line, &m)
		var resp *http.Response
		for try := 0; try < 2; try++ {
			if base == "" {
				if base, stop, err = connect(ctx); err != nil {
					base = ""
					break
				}
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/mcp", bytes.NewReader(line))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Authorization", "Bearer "+token)
			if version != "" {
				req.Header.Set("Mcp-Protocol-Version", version)
			}
			if resp, err = hc.Do(req); err == nil {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			stop()
			base, stop = "", func() {}
		}
		if resp == nil {
			if m.ID != nil {
				writeRPCError(out, m.ID, "could not reach the director: "+errOr(err))
			}
			continue
		}
		msgs, ferr := responseMessages(resp)
		if ferr != nil {
			if m.ID != nil {
				writeRPCError(out, m.ID, ferr.Error())
			}
			continue
		}
		for _, msg := range msgs {
			if m.Method == "initialize" {
				var r struct {
					Result struct {
						ProtocolVersion string `json:"protocolVersion"`
					} `json:"result"`
				}
				if json.Unmarshal(msg, &r) == nil && r.Result.ProtocolVersion != "" {
					version = r.Result.ProtocolVersion
				}
			}
			var c bytes.Buffer
			if json.Compact(&c, msg) != nil {
				continue
			}
			c.WriteByte('\n')
			if _, err := out.Write(c.Bytes()); err != nil {
				return err
			}
		}
	}
}

func errOr(err error) string {
	if err == nil {
		return "unknown error"
	}
	return clean(err.Error())
}

// readLine reads one newline-terminated line of at most maxMessage bytes.
func readLine(rd *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		part, err := rd.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > maxMessage {
			return nil, fmt.Errorf("a message over %d bytes", maxMessage)
		}
		switch {
		case err == nil:
			return buf, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(buf) > 0:
			return buf, nil
		default:
			return nil, err
		}
	}
}

// responseMessages returns the JSON-RPC messages in the director's answer.
func responseMessages(resp *http.Response) ([][]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMessage))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("director: %s: %s", resp.Status, clean(strings.TrimSpace(string(body))))
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		var msgs [][]byte
		for _, ev := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n\n") {
			var data []string
			for _, l := range strings.Split(ev, "\n") {
				if v, ok := strings.CutPrefix(l, "data:"); ok {
					data = append(data, strings.TrimPrefix(v, " "))
				}
			}
			if len(data) > 0 {
				msgs = append(msgs, []byte(strings.Join(data, "\n")))
			}
		}
		return msgs, nil
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}
	return [][]byte{body}, nil
}

func writeRPCError(out io.Writer, id json.RawMessage, msg string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": msg}})
	out.Write(append(b, '\n'))
}

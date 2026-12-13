package uir

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/flanksource/repomap/deps"
)

// Protocol is the producer protocol this server speaks; uir's client refuses any other value.
const Protocol = "uir-producer/1"

const (
	methodInitialize  = "initialize"
	methodPublication = "publication"
	methodShutdown    = "shutdown"
)

// JSON-RPC 2.0 error codes; codeProducerFailed is in the implementation-defined server range.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeProducerFailed = -32000
)

// FactsFunc collects the facts for the repository containing path; production uses deps.Facts.
type FactsFunc func(ctx context.Context, path string, opts deps.FactsOptions) (*deps.FactSet, error)

// Server speaks newline-delimited JSON-RPC 2.0. Only responses are written to the output; callers
// send logs and progress to stderr.
type Server struct {
	Facts   FactsFunc
	Version string
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC error object. Data carries the producer's error text.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

type initializeResult struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Protocol string   `json:"protocol"`
	Methods  []string `json:"methods"`
}

type publicationParams struct {
	Path     string `json:"path"`
	Security bool   `json:"security"`
}

// Serve reads requests from in until shutdown or end of input. A protocol-level fault answers with
// an error object and the loop continues; only an unreadable input or unwritable output ends it.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if s.Facts == nil || s.Version == "" {
		return errors.New("uir server needs a facts function and a version")
	}
	reader := bufio.NewReader(in)
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			done, handleErr := s.handleLine(ctx, line, out)
			if handleErr != nil || done {
				return handleErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read request: %w", err)
		}
	}
}

// handleLine answers one request line and reports whether the session is over.
func (s *Server) handleLine(ctx context.Context, line []byte, out io.Writer) (bool, error) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return false, write(out, response{ID: json.RawMessage("null"), Error: &RPCError{Code: codeParseError, Message: "parse error", Data: err.Error()}})
	}
	result, rpcErr := s.dispatch(ctx, req)
	if len(req.ID) == 0 {
		return req.Method == methodShutdown && rpcErr == nil, nil
	}
	resp := response{ID: req.ID, Result: result, Error: rpcErr}
	return req.Method == methodShutdown && rpcErr == nil, write(out, resp)
}

func (s *Server) dispatch(ctx context.Context, req request) (json.RawMessage, *RPCError) {
	switch {
	case req.JSONRPC != "2.0" || req.Method == "":
		return nil, &RPCError{Code: codeInvalidRequest, Message: "invalid request: jsonrpc must be \"2.0\" and method is required"}
	case req.Method == methodInitialize:
		return marshalResult(initializeResult{Name: "repomap", Version: s.Version, Protocol: Protocol, Methods: []string{methodInitialize, methodPublication, methodShutdown}})
	case req.Method == methodShutdown:
		return json.RawMessage("null"), nil
	case req.Method == methodPublication:
		return s.publication(ctx, req.Params)
	}
	return nil, &RPCError{Code: codeMethodNotFound, Message: "method not found", Data: req.Method}
}

func (s *Server) publication(ctx context.Context, raw json.RawMessage) (json.RawMessage, *RPCError) {
	var params publicationParams
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&params); err != nil || params.Path == "" {
		return nil, &RPCError{Code: codeInvalidParams, Message: "invalid params: publication takes {\"path\": string, \"security\": bool}", Data: fmt.Sprint(err)}
	}
	payload, err := s.buildPublication(ctx, params)
	if err != nil {
		return nil, &RPCError{Code: codeProducerFailed, Message: "publication failed: " + err.Error(), Data: map[string]any{
			"error": err.Error(), "path": params.Path, "security": params.Security,
		}}
	}
	return marshalResult(payload)
}

func (s *Server) buildPublication(ctx context.Context, params publicationParams) (PublicationPayload, error) {
	facts, err := s.Facts(ctx, params.Path, deps.FactsOptions{Security: params.Security})
	if err != nil {
		return PublicationPayload{}, err
	}
	if facts == nil {
		return PublicationPayload{}, errors.New("facts function returned no facts")
	}
	sources, err := readSources(facts)
	if err != nil {
		return PublicationPayload{}, err
	}
	return Publication(facts, sources)
}

// readSources reads the bytes of every manifest from the repository root.
func readSources(facts *deps.FactSet) (map[string][]byte, error) {
	sources := make(map[string][]byte, len(facts.Manifests))
	for _, manifest := range facts.Manifests {
		if !filepath.IsLocal(filepath.FromSlash(manifest.Path)) {
			return nil, fmt.Errorf("manifest path %q is not inside the repository", manifest.Path)
		}
		data, err := os.ReadFile(filepath.Join(facts.Root.Dir, filepath.FromSlash(manifest.Path)))
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", manifest.Path, err)
		}
		sources[manifest.Path] = data
	}
	return sources, nil
}

func marshalResult(value any) (json.RawMessage, *RPCError) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, &RPCError{Code: codeProducerFailed, Message: "encode result: " + err.Error()}
	}
	return encoded, nil
}

func write(out io.Writer, resp response) error {
	resp.JSONRPC = "2.0"
	encoded, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	if _, err := out.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write response: %w", err)
	}
	return nil
}

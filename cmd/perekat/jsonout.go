package main

import (
	"encoding/json"
	"io"
	"os"
)

// JSONEnvelopeVersion is the version of the --json document shape. It is 1
// until an incompatible change is made, and then it is raised.
const JSONEnvelopeVersion = 1

// jsonEnvelope is the stable shape of a --json answer:
//
//	{"version":1,"command":"devices","data":[...]}
//	{"version":1,"command":"devices","error":{"message":"..."}}
//
// Exactly one of data and error is present. A command that fails still exits
// non-zero, so a script can check the code or read the error.
type jsonEnvelope struct {
	Version int        `json:"version"`
	Command string     `json:"command"`
	Data    any        `json:"data,omitempty"`
	Error   *jsonError `json:"error,omitempty"`
}

// jsonError is the error object of the envelope.
type jsonError struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// newJSONEnvelope builds the document for one command result. Data is kept
// next to an error when the command has a partial result (a failed doctor
// still shows what it found); it is absent when there is nothing to show.
func newJSONEnvelope(command string, data any, err error) jsonEnvelope {
	env := jsonEnvelope{Version: JSONEnvelopeVersion, Command: command, Data: data}
	if err != nil {
		env.Error = &jsonError{Message: err.Error()}
	}
	return env
}

// writeJSONEnvelope prints one envelope. It is the only writer, so every
// command emits the same shape.
func writeJSONEnvelope(w io.Writer, command string, data any, err error) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(newJSONEnvelope(command, data, err))
}

// emitJSON prints the envelope on stdout and returns err, so main still exits
// non-zero after the error was reported in the document.
func emitJSON(command string, data any, err error) error {
	return jsonResult(os.Stdout, command, data, err)
}

// jsonResult is emitJSON with an explicit writer, for commands that keep one
// for tests.
func jsonResult(w io.Writer, command string, data any, err error) error {
	if werr := writeJSONEnvelope(w, command, data, err); werr != nil {
		return werr
	}
	return err
}

// splitJSONFlag takes --json (or -json) out of arguments and leaves the rest
// in order, so a command keeps its existing grammar. A "--" ends flag reading
// and is dropped, so a file named --json can still be passed.
func splitJSONFlag(args []string) (rest []string, asJSON bool) {
	rest = make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			rest = append(rest, args[i+1:]...)
			return rest, asJSON
		}
		if a == "--json" || a == "-json" {
			asJSON = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, asJSON
}

// runPlain runs the plain form of a command, or with --json collects one value
// and prints it in the envelope. Both forms get the same arguments.
func runPlain(args []string, command string, plain func([]string) error, collect func([]string) (any, error)) error {
	rest, asJSON := splitJSONFlag(args)
	if !asJSON {
		return plain(rest)
	}
	data, err := collect(rest)
	return emitJSON(command, data, err)
}

// SPDX-License-Identifier: AGPL-3.0-only

package tools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Status describes whether an optional executable can run on this host.
type Status struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// DetectAll probes optional media executables without making their absence fatal.
func DetectAll(ctx context.Context) map[string]Status {
	return map[string]Status{
		"ffmpeg": detect(ctx, "ffmpeg", "-version"),
		"yt-dlp": detect(ctx, "yt-dlp", "--version"),
	}
}

func detect(ctx context.Context, name, versionArg string) Status {
	status := Status{Name: name, Reason: "not found"}
	path, err := exec.LookPath(filepath.Join(".", "bin", name))
	if err != nil {
		path, err = exec.LookPath(name)
	}
	if err != nil {
		return status
	}
	status.Path = path
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(probeCtx, path, versionArg)
	output := &boundedOutput{limit: 4096}
	stderr := &boundedOutput{limit: 4096}
	command.Stdout = output
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		status.Reason = "found but could not run"
		return status
	}
	status.Available = true
	status.Reason = ""
	versionOutput := output.String()
	if versionOutput == "" {
		versionOutput = stderr.String()
	}
	status.Version = strings.TrimSpace(strings.SplitN(versionOutput, "\n", 2)[0])
	if status.Version == "" {
		status.Version = "version unavailable"
	}
	return status
}

type boundedOutput struct {
	bytes.Buffer
	limit int
}

func (output *boundedOutput) Write(value []byte) (int, error) {
	length := len(value)
	if output.Len() < output.limit {
		remaining := output.limit - output.Len()
		if len(value) > remaining {
			value = value[:remaining]
		}
		_, _ = output.Buffer.Write(value)
	}
	return length, nil
}

// Availability returns a command-friendly view of detected tool states.
func Availability(statuses map[string]Status) map[string]bool {
	result := make(map[string]bool, len(statuses))
	for name, status := range statuses {
		result[name] = status.Available
	}
	return result
}

// MissingReason describes why an optional command is unavailable.
func MissingReason(statuses map[string]Status, name string) string {
	status, ok := statuses[name]
	if !ok {
		return fmt.Sprintf("%s is unavailable", name)
	}
	if status.Reason == "" {
		return fmt.Sprintf("%s is unavailable", name)
	}
	return fmt.Sprintf("%s is unavailable (%s)", name, status.Reason)
}

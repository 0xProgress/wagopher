// SPDX-License-Identifier: AGPL-3.0-only

package tools

import (
	"testing"
)

func TestBoundedOutputKeepsLimitAndReportsFullWrite(t *testing.T) {
	output := &boundedOutput{limit: 3}
	written, err := output.Write([]byte("version text"))
	if err != nil {
		t.Fatal(err)
	}
	if written != len("version text") {
		t.Fatalf("reported write length %d", written)
	}
	if output.String() != "ver" {
		t.Fatalf("stored output %q", output.String())
	}
}

func TestAvailabilityCopiesDetectedStates(t *testing.T) {
	status := map[string]Status{"ffmpeg": {Name: "ffmpeg", Available: true}}
	available := Availability(status)
	status["ffmpeg"] = Status{Available: false}
	if !available["ffmpeg"] || available["yt-dlp"] {
		t.Fatalf("availability = %#v", available)
	}
}

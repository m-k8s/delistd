// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"maps"
	"testing"
)

func TestProfilesByAddress(t *testing.T) {
	own := &MailConfig{Email: &EmailConfig{From: "bob@mail.example"}}
	cfg := &Config{Email: EmailConfig{From: "Shared@home.example"}, Profiles: []NamedProfile{
		{ID: "jane", Profile: Profile{Email: "Jane@home.example"}},
		{ID: "kim", Profile: Profile{Email: "kim@home.example"}},
		{ID: "bob", Profile: Profile{Email: "bob@old.example"}, Mail: own},
	}}
	want := map[string]string{"jane@home.example": "jane", "kim@home.example": "kim", "bob@old.example": "bob", "bob@mail.example": "bob"}
	if got := cfg.ProfilesByAddress(); !maps.Equal(got, want) {
		t.Errorf("ProfilesByAddress = %v, want %v (shared@ belongs to two profiles)", got, want)
	}
}

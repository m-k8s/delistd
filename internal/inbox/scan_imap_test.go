// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package inbox

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/drumandbytes/delistd/internal/history"
)

// brokerStore is a history with a request to acme.
func brokerStore(t *testing.T) *history.Store {
	t.Helper()
	store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Add(&history.Record{ProfileID: "jane", BrokerID: "acme", BrokerName: "Acme", Email: "privacy@acme.example",
		Template: "gdpr", Status: history.StatusSent, SentAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return store
}

// scanStore is brokerStore plus an account deletion request.
func scanStore(t *testing.T, platform, to string) *history.Store {
	t.Helper()
	store := brokerStore(t)
	if err := store.AddAccountRequest(&history.AccountRequest{ProfileID: "jane", PlatformID: platform, To: to, Subject: "s", Body: "b",
		Method: history.AccountMailSMTP, Status: "sent", SentAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return store
}

// One scan reads the folder once, and both the broker reply and the account
// reply come out of that single pass.
func TestScanAndStoreFetchesOnceForBrokersAndAccounts(t *testing.T) {
	f := newIMAPFixture(t, true)
	f.Deliver(t, "INBOX", "privacy@acme.example", "Re: Erasure request", "Your data has been deleted.")
	f.Deliver(t, "INBOX", "support@kick.com", "Re: Account deletion request", "We have deleted your account and all data.")
	f.Deliver(t, "INBOX", "friend@other.example", "Lunch?", "Noon?")
	m := f.connect(t)
	store := scanStore(t, "kick", "support@kick.com")

	res, err := m.ScanAndStore(context.Background(), store, ScanOptions{Days: 7})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Searches(); got != 1 {
		t.Errorf("searches = %d, want 1", got)
	}
	if len(res.New) != 1 || res.New[0].Email.BrokerID != "acme" || res.AccountReplies != 1 {
		t.Fatalf("res = %+v", res)
	}
	if got, _ := store.AccountRequests("jane"); got["kick"].ReplyType == "" {
		t.Errorf("account reply not recorded: %+v", got["kick"])
	}
	// account reply moved (default mode); the broker reply stays without AutoArchive
	if f.Count(t, "Delistd") != 1 || f.Count(t, "INBOX") != 3-1+1 { // +1: the memory backend's sample message
		t.Errorf("Delistd %d, INBOX %d", f.Count(t, "Delistd"), f.Count(t, "INBOX"))
	}
}

func TestScanAndStoreWithoutAccountRequestsFetchesOnce(t *testing.T) {
	f := newIMAPFixture(t, true)
	f.Deliver(t, "INBOX", "privacy@acme.example", "Re: Erasure request", "Your data has been deleted.")
	m := f.connect(t)
	res, err := m.ScanAndStore(context.Background(), brokerStore(t), ScanOptions{Days: 7})
	if err != nil || len(res.New) != 1 || res.AccountReplies != 0 || f.Searches() != 1 {
		t.Fatalf("res %+v, err %v, searches %d", res, err, f.Searches())
	}
}

// A mail that answers both a broker request and an account request is stored
// for both when it stays in the inbox. With AutoArchive the broker step moves
// it first and the account scan never saw it afterwards; that is unchanged.
func TestScanAndStoreMailMatchingBrokerAndAccount(t *testing.T) {
	for _, auto := range []bool{false, true} {
		f := newIMAPFixture(t, true)
		f.cfg.AutoArchive = auto
		f.Deliver(t, "INBOX", "privacy@acme.example", "Re: Account deletion request", "We have deleted your account and all data.")
		f.Deliver(t, "INBOX", "support@kick.com", "Re: Account deletion request", "We have deleted your account and all data.")
		m := f.connect(t)
		store := scanStore(t, "acme-account", "privacy@acme.example")

		res, err := m.ScanAndStore(context.Background(), store, ScanOptions{Days: 7})
		if err != nil || len(res.New) != 1 {
			t.Fatalf("auto=%v: res %+v, err %v", auto, res, err)
		}
		wantAcct := 1
		if auto {
			wantAcct = 0
		}
		if res.AccountReplies != wantAcct || f.Searches() != 1 {
			t.Errorf("auto=%v: account replies %d (want %d), searches %d", auto, res.AccountReplies, wantAcct, f.Searches())
		}
		// auto: archived once by the broker step; else moved once by the account tidy. Never twice.
		if f.Count(t, "Delistd") != 1 {
			t.Errorf("auto=%v: Delistd has %d, want 1", auto, f.Count(t, "Delistd"))
		}
	}
}

// The archive folder is read for broker replies only; an account-looking reply
// that sits there is not stored as an account reply.
func TestScanAndStoreArchiveFolderIsNotScannedForAccountReplies(t *testing.T) {
	f := newIMAPFixture(t, true)
	f.Deliver(t, "Delistd", "support@kick.com", "Re: Account deletion request", "We have deleted your account and all data.")
	f.Deliver(t, "Delistd", "privacy@acme.example", "Re: Erasure request", "Your data has been deleted.")
	m := f.connect(t)
	store := scanStore(t, "kick", "support@kick.com")

	res, err := m.ScanAndStore(context.Background(), store, ScanOptions{Days: 7, IncludeArchive: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.AccountReplies != 0 || len(res.New) != 1 || res.New[0].Email.BrokerID != "acme" {
		t.Errorf("res = %+v", res)
	}
	if got, _ := store.AccountRequests("jane"); got["kick"].ReplyType != "" {
		t.Errorf("archive mail stored as account reply: %+v", got["kick"])
	}
	if f.Searches() != 2 {
		t.Errorf("searches = %d, want 2 (inbox + archive)", f.Searches())
	}
}

// The catalog lists companies people also have accounts with, so a broker's
// domain alone does not make a mail a reply: it must follow a request.
func TestScanAndStoreKeepsOnlyMailThatFollowsARequest(t *testing.T) {
	now := time.Now()
	sent := func(brokerID string, status history.Status, at time.Time) history.Record {
		return history.Record{ProfileID: "jane", BrokerID: brokerID, BrokerName: brokerID, Email: "privacy@" + brokerID + ".example",
			Template: "gdpr", Status: status, SentAt: at, MessageID: "<sent-" + brokerID + "@delistd.example>"}
	}
	for _, tt := range []struct {
		name     string
		requests []history.Record
		headers  []string
		want     int
	}{
		{name: "never contacted", requests: []history.Record{sent("globex", history.StatusSent, now.Add(-72*time.Hour))}, want: 0},
		{name: "request failed", requests: []history.Record{sent("acme", history.StatusFailed, now.Add(-72*time.Hour))}, want: 0},
		{name: "older than the first request", requests: []history.Record{sent("acme", history.StatusSent, now)}, want: 0},
		{name: "after the first request", requests: []history.Record{sent("acme", history.StatusSent, now.Add(-72*time.Hour))}, want: 1},
		{name: "between two requests", requests: []history.Record{
			sent("acme", history.StatusSent, now.Add(-72*time.Hour)), sent("acme", history.StatusSent, now)}, want: 1},
		{name: "unconfirmed request", requests: []history.Record{sent("acme", history.StatusUnconfirmed, now.Add(-72*time.Hour))}, want: 1},
		{name: "marked sent hours after the reply", requests: []history.Record{sent("acme", history.StatusSent, now.Add(-40*time.Hour))}, want: 1},
		{name: "quotes a request to another broker", requests: []history.Record{sent("globex", history.StatusSent, now.Add(-72*time.Hour))},
			headers: []string{"In-Reply-To: <sent-globex@delistd.example>"}, want: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newIMAPFixture(t, true)
			f.DeliverWithHeaders(t, "INBOX", "news@acme.example", "Your privacy settings", "Please confirm your new device.", now.Add(-48*time.Hour), tt.headers...)
			m := f.connect(t)
			store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = store.Close() }()
			for _, r := range tt.requests {
				if err := store.Add(&r); err != nil {
					t.Fatal(err)
				}
			}

			res, err := m.ScanAndStore(context.Background(), store, ScanOptions{Days: 7})
			if err != nil || len(res.New) != tt.want {
				t.Fatalf("stored %d replies (err %v), want %d", len(res.New), err, tt.want)
			}
			// what the scan leaves out can still be filed by hand
			left, err := m.Unmatched(context.Background(), store, 7)
			if err != nil || len(left) != 1-tt.want {
				t.Errorf("unmatched lists %d mails (err %v), want %d", len(left), err, 1-tt.want)
			}
		})
	}
}

// Two profiles wrote to the same broker. An answer that quotes neither request
// goes to the profile it was sent to, not to the one that wrote last.
func TestScanAndStoreFilesReplyUnderTheProfileItWasSentTo(t *testing.T) {
	const janes = "username@example.com" // where the fixture delivers
	for _, tt := range []struct {
		name     string
		profiles map[string]string
		headers  []string
		want     string
	}{
		{name: "sent to jane", profiles: map[string]string{janes: "jane"}, want: "jane"},
		{name: "sent to jane, quotes bob's request", profiles: map[string]string{janes: "jane"}, headers: []string{"In-Reply-To: <sent-bob@delistd.example>"}, want: "bob"},
		{name: "sent to a profile that never wrote", profiles: map[string]string{janes: "kim"}, want: "bob"},
		{name: "sent to an unknown address", want: "bob"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newIMAPFixture(t, true)
			now := time.Now()
			f.DeliverWithHeaders(t, "INBOX", "privacy@acme.example", "Your request", "We have received it.", now, tt.headers...)
			m := f.connect(t)
			m.SetProfiles(tt.profiles)
			store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = store.Close() }()
			for id, at := range map[string]time.Time{"jane": now.Add(-2 * time.Hour), "bob": now.Add(-time.Hour)} {
				if err := store.Add(&history.Record{ProfileID: id, BrokerID: "acme", BrokerName: "Acme", Email: "privacy@acme.example",
					Template: "gdpr", Status: history.StatusSent, SentAt: at, MessageID: "<sent-" + id + "@delistd.example>"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.ScanAndStore(context.Background(), store, ScanOptions{Days: 7}); err != nil {
				t.Fatal(err)
			}
			if got, err := store.GetBrokerResponses(tt.want, "", false, 10); err != nil || len(got) != 1 {
				t.Errorf("%s has %d replies (err %v), want 1", tt.want, len(got), err)
			}
		})
	}
}

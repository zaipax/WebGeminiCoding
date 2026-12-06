package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAuditRetainsEntriesAcrossRestart(t *testing.T) {
	a := fixture(t)
	a.audit("read", "project", time.Now(), nil)
	a.audit("bash", "project", time.Now(), errors.New("command failed"))
	a.audit("batch_write", "project", time.Now(), nil)
	restarted := NewApp(a.Store)
	if len(restarted.auditLog) != 3 {
		t.Fatalf("restart lost audit entries: want 3, got %d", len(restarted.auditLog))
	}
	if !restarted.auditLog[0].Success || restarted.auditLog[1].Error != "command failed" || restarted.auditLog[2].Tool != "batch_write" {
		t.Fatal("restart changed stored results")
	}
}

func TestAuditPersistentRetentionAndRedaction(t *testing.T) {
	a := fixture(t)
	secret := a.Store.Secrets().Bearer
	for i := 0; i < 205; i++ {
		a.audit("read", fmt.Sprintf("workspace-%d", i), time.Now(), fmt.Errorf("failure %d: %s", i, secret))
	}
	b, err := os.ReadFile(filepath.Join(a.Store.Dir, auditFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatal("credential stored in journal")
	}
	var disk auditDiskState
	if err = json.Unmarshal(b, &disk); err != nil {
		t.Fatal(err)
	}
	if len(disk.Entries) != 200 || disk.Entries[0].Workspace != "workspace-5" {
		t.Fatal("disk retention does not keep the most recent 200")
	}
	restarted := NewApp(a.Store)
	if len(restarted.auditLog) != 200 || restarted.auditLog[0].Workspace != "workspace-5" || restarted.auditStorageError != "" {
		t.Fatal("restart retention failed", restarted.auditStorageError)
	}
}

func TestAuditDamagedJournalIsPreserved(t *testing.T) {
	for name, body := range map[string]string{"invalid-json": `{"version":1,"entries":[broken`, "unsupported-version": `{"version":99,"entries":[]}`} {
		t.Run(name, func(t *testing.T) {
			a := fixture(t)
			path := filepath.Join(a.Store.Dir, auditFileName)
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			restarted := NewApp(a.Store)
			if restarted.auditStorageError == "" || !restarted.auditStorageBlocked {
				t.Fatal("damaged history silently ignored")
			}
			restarted.audit("read", "project", time.Now(), nil)
			actual, err := os.ReadFile(path)
			if err != nil || string(actual) != body {
				t.Fatal("damaged history was overwritten")
			}
			response := adminRequest(restarted, "GET", "/api/state", a.Store.Secrets().Admin, "")
			if !strings.Contains(response.Body.String(), "audit_storage_error") || !strings.Contains(response.Body.String(), "原 audit.json 已保留") {
				t.Fatal("storage problem missing from admin API")
			}
		})
	}
}

func TestAuditSaveFailureIsVisibleAndRecovers(t *testing.T) {
	a := fixture(t)
	path := filepath.Join(a.Store.Dir, auditFileName)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	a.audit("read", "project", time.Now(), nil)
	if a.auditStorageError == "" || len(a.auditLog) != 1 || !a.auditLog[0].Success {
		t.Fatal("persistence failure lost memory data or changed tool outcome")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	a.audit("bash", "project", time.Now(), errors.New("failed"))
	if a.auditStorageError != "" {
		t.Fatal("storage warning did not clear after recovery")
	}
	restarted := NewApp(a.Store)
	if len(restarted.auditLog) != 2 {
		t.Fatal("recovery did not persist pending entries")
	}
}

func TestAuditConcurrentWritesProduceValidJournal(t *testing.T) {
	a := fixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); a.audit("read", fmt.Sprintf("workspace-%d", i), time.Now(), nil) }(i)
	}
	wg.Wait()
	restarted := NewApp(a.Store)
	names := map[string]bool{}
	for _, entry := range restarted.auditLog {
		names[entry.Workspace] = true
	}
	if len(restarted.auditLog) != 40 || len(names) != 40 || restarted.auditStorageError != "" {
		t.Fatal("concurrent entries were lost or journal corrupted", restarted.auditStorageError)
	}
}

func TestAuditEscapedSummariesFitJournalLimit(t *testing.T) {
	a := fixture(t)
	entries := make([]AuditEntry, 201)
	for i := range entries {
		entries[i] = AuditEntry{Time: time.Now(), Tool: "read", Workspace: "project", Error: strings.Repeat("<", auditErrorBytes)}
	}
	if err := saveJSON(filepath.Join(a.Store.Dir, auditFileName), auditDiskState{Version: 1, Entries: entries}); err != nil {
		t.Fatal(err)
	}
	restarted := NewApp(a.Store)
	if len(restarted.auditLog) != 200 || restarted.auditStorageError != "" {
		t.Fatal("legitimate escaped summaries exceed load limit", restarted.auditStorageError)
	}
	restarted.audit("read", "project", time.Now(), nil)
	b, err := os.ReadFile(filepath.Join(a.Store.Dir, auditFileName))
	if err != nil || len(b) > maxAuditFileBytes {
		t.Fatal("journal cannot load its own maximum output", len(b), err)
	}
}

func TestAuditLoadDoesNotRewriteExistingJournal(t *testing.T) {
	a := fixture(t)
	path := filepath.Join(a.Store.Dir, auditFileName)
	original := `{"version":1,"entries":[],"metadata":"preserve on read"}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	reloaded := NewApp(a.Store)
	if reloaded.auditStorageError != "" {
		t.Fatal(reloaded.auditStorageError)
	}
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != original {
		t.Fatal("read-only initialization changed the journal")
	}
}

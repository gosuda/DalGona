package client

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json/jsontext"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPairingThatCannotPublishRemovesItsCredentialAndAsksForRevocation(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine := strings.Repeat("1", 64)
	home := t.TempDir()
	paired := rpc.MachineReply{Version: rpc.MachineVersion, MachineID: machine, Credential: strings.Repeat("A", 43), Device: &rpc.PairedDevice{ID: "d1", Label: "workstation"}}
	peer, _ := startRelayServer(t, files, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rpc.MachineIdentityPath {
			bareStatus(w, http.StatusNoContent, machine, "")
			return
		}
		rival := config.RemoteSpec{Kind: config.RemoteDevice, URL: "https://rival.example", MachineID: strings.Repeat("2", 64), PublicKeyPin: strings.Repeat("3", 64), TokenFile: filepath.Join(home, "rival.json")}
		if err := config.WriteSettings(home, config.SettingEdit{Key: "remotes.work", Value: remoteTable(rival)}); err != nil {
			t.Errorf("publish the rival endpoint: %v", err)
		}
		if err := rpc.WriteMachineFrame(w, paired); err != nil {
			t.Errorf("write the exchange reply: %v", err)
		}
	})
	card := rpc.PairingCard{Origin: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:])}
	remotes := NewRemotes(config.Config{Home: home, TLSCAFile: files.cert}, nil)
	_, err := remotes.PairDevice(t.Context(), "work", card, "test-only-grant", "workstation")
	if err == nil || !strings.Contains(err.Error(), "revoke it on the daemon and issue a new grant") {
		t.Fatalf("pairing whose endpoint could not be published = %v, want the revoke guidance", err)
	}
	stored, readErr := os.ReadDir(filepath.Join(home, "devices"))
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	if len(stored) != 0 {
		t.Fatalf("an unpublished pairing left credential files %v", stored)
	}
}

func TestPublicationErrorKeepsReferencedDeviceCredential(t *testing.T) {
	home := t.TempDir()
	remotes := NewRemotes(config.Config{Home: home}, nil)
	tokenFile := filepath.Join(home, "devices", "paired.json")
	spec := config.RemoteSpec{Kind: config.RemoteDevice, URL: "https://work.example", MachineID: strings.Repeat("1", 64), PublicKeyPin: strings.Repeat("2", 64), TokenFile: tokenFile}
	_, err := remotes.addMachine(t.Context(), "work", func() (config.RemoteSpec, error) {
		writeDeviceCredential(t, tokenFile, strings.Repeat("A", 43))
		return spec, config.WriteSettings(home, config.SettingEdit{Key: "remotes.work", Value: remoteTable(spec)})
	})
	if _, statErr := os.Stat(tokenFile); statErr != nil {
		t.Fatalf("publication error %v removed the recorded credential: %v", err, statErr)
	}
	if err == nil || strings.Contains(err.Error(), "revoke") {
		t.Fatalf("expected a publication error without revocation guidance, got %v", err)
	}
}

func TestPublicationErrorKeepsCredentialReferencedByAnotherEndpoint(t *testing.T) {
	home := t.TempDir()
	remotes := NewRemotes(config.Config{Home: home}, nil)
	tokenFile := filepath.Join(home, "devices", "paired.json")
	spec := config.RemoteSpec{Kind: config.RemoteDevice, URL: "https://work.example", MachineID: strings.Repeat("1", 64), PublicKeyPin: strings.Repeat("2", 64), TokenFile: tokenFile}
	_, err := remotes.addMachine(t.Context(), "work", func() (config.RemoteSpec, error) {
		writeDeviceCredential(t, tokenFile, strings.Repeat("A", 43))
		rival := spec
		rival.TokenFile = filepath.Join(home, "rival.json")
		alias := filepath.Join(t.TempDir(), "home")
		if err := os.Symlink(home, alias); err != nil {
			t.Skipf("cannot create home alias: %v", err)
		}
		saved := spec
		saved.TokenFile = filepath.Join(alias, "devices", "paired.json")
		return spec, config.WriteSettings(home,
			config.SettingEdit{Key: "remotes.work", Value: remoteTable(rival)},
			config.SettingEdit{Key: "remotes.saved", Value: remoteTable(saved)})
	})
	if _, statErr := os.Stat(tokenFile); statErr != nil {
		t.Fatalf("publication error %v removed saved endpoint credential: %v", err, statErr)
	}
	if err == nil || !strings.Contains(err.Error(), "credential retained") {
		t.Fatalf("expected retention guidance, got %v", err)
	}
}

func TestInvalidPairingKeepsCredentialReferencedBySavedEndpoint(t *testing.T) {
	home := t.TempDir()
	remotes := NewRemotes(config.Config{Home: home}, nil)
	tokenFile := filepath.Join(home, "devices", "paired.json")
	spec := config.RemoteSpec{Kind: config.RemoteDevice, URL: "https://work.example", MachineID: strings.Repeat("1", 64), PublicKeyPin: strings.Repeat("2", 64), TokenFile: tokenFile}
	_, err := remotes.addMachine(t.Context(), "work", func() (config.RemoteSpec, error) {
		writeDeviceCredential(t, tokenFile, strings.Repeat("A", 43))
		if err := config.WriteSettings(home, config.SettingEdit{Key: "remotes.saved", Value: remoteTable(spec)}); err != nil {
			t.Fatal(err)
		}
		spec.URL = ""
		return spec, nil
	})
	if _, statErr := os.Stat(tokenFile); statErr != nil {
		t.Fatalf("validation error %v removed saved endpoint credential: %v", err, statErr)
	}
	if err == nil || !strings.Contains(err.Error(), "credential retained") {
		t.Fatalf("expected retention guidance, got %v", err)
	}
}

func TestEnrolledDeviceIsRecordedAfterItsContextEnds(t *testing.T) {
	home := t.TempDir()
	remotes := NewRemotes(config.Config{Home: home}, nil)
	tokenFile := filepath.Join(home, "devices", "paired.json")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spec := config.RemoteSpec{Kind: config.RemoteDevice, URL: "https://work.example", MachineID: strings.Repeat("1", 64), PublicKeyPin: strings.Repeat("2", 64), TokenFile: tokenFile}
	got, err := remotes.addMachine(ctx, "work", func() (config.RemoteSpec, error) {
		if err := auth.WriteSecure(tokenFile, func(e *jsontext.Encoder) error { return e.WriteToken(jsontext.String(strings.Repeat("A", 43))) }); err != nil {
			return config.RemoteSpec{}, err
		}
		cancel()
		return spec, nil
	})
	if err != nil || got != spec {
		t.Fatalf("enrollment that outlived its context = %+v, %v; want the paired endpoint recorded", got, err)
	}
	if recorded, specErr := remotes.Spec("work"); specErr != nil || recorded != spec {
		t.Fatalf("recorded endpoint = %+v, %v; want %+v", recorded, specErr, spec)
	}
	if _, statErr := os.Stat(tokenFile); statErr != nil {
		t.Fatalf("recorded endpoint lost its credential: %v", statErr)
	}
}

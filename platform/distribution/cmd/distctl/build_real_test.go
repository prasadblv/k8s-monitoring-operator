package main

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTar(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	for name, content := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestParseOCIIndexArchiveFlatAndNested(t *testing.T) {
	work := t.TempDir()
	amd := "sha256:" + strings.Repeat("a", 64)
	arm := "sha256:" + strings.Repeat("b", 64)

	flat := filepath.Join(work, "flat.tar")
	writeTar(t, flat, map[string]string{
		"oci-layout": `{"imageLayoutVersion":"1.0.0"}`,
		"index.json": `{"schemaVersion":2,"manifests":[
		  {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + amd + `","platform":{"os":"linux","architecture":"amd64"}},
		  {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + arm + `","platform":{"os":"linux","architecture":"arm64"}},
		  {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:` + strings.Repeat("c", 64) + `","platform":{"os":"unknown","architecture":"unknown"}}
		]}`,
	})
	got, err := parseOCIIndexArchive(flat)
	if err != nil {
		t.Fatal(err)
	}
	if got["linux/amd64"] != amd || got["linux/arm64"] != arm || len(got) != 2 {
		t.Fatalf("unexpected flat platform digests: %+v", got)
	}

	nestedDigest := "sha256:" + strings.Repeat("d", 64)
	nested := filepath.Join(work, "nested.tar")
	writeTar(t, nested, map[string]string{
		"index.json": `{"schemaVersion":2,"manifests":[
		  {"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` + nestedDigest + `"}
		]}`,
		"blobs/sha256/" + strings.Repeat("d", 64): `{"schemaVersion":2,"manifests":[
		  {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + amd + `","platform":{"os":"linux","architecture":"amd64"}},
		  {"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + arm + `","platform":{"os":"linux","architecture":"arm64"}}
		]}`,
	})
	gotNested, err := parseOCIIndexArchive(nested)
	if err != nil {
		t.Fatal(err)
	}
	if gotNested["linux/amd64"] != amd || gotNested["linux/arm64"] != arm {
		t.Fatalf("unexpected nested platform digests: %+v", gotNested)
	}
}

func TestParseOCIIndexArchiveRejectsMissingPlatformOrIndex(t *testing.T) {
	work := t.TempDir()
	missingArm := filepath.Join(work, "missing-arm.tar")
	writeTar(t, missingArm, map[string]string{
		"index.json": `{"schemaVersion":2,"manifests":[
		  {"digest":"sha256:` + strings.Repeat("a", 64) + `","platform":{"os":"linux","architecture":"amd64"}}
		]}`,
	})
	if _, err := parseOCIIndexArchive(missingArm); err == nil {
		t.Fatal("archive missing linux/arm64 must be rejected")
	}
	noIndex := filepath.Join(work, "no-index.tar")
	writeTar(t, noIndex, map[string]string{"oci-layout": "{}"})
	if _, err := parseOCIIndexArchive(noIndex); err == nil {
		t.Fatal("archive without index.json must be rejected")
	}
	badIndex := filepath.Join(work, "bad-index.tar")
	writeTar(t, badIndex, map[string]string{"index.json": "{"})
	if _, err := parseOCIIndexArchive(badIndex); err == nil {
		t.Fatal("malformed index.json must be rejected")
	}
}

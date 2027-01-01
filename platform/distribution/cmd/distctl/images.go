package main

import (
	"encoding/json"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/bundle"
)

// cmdImages lists release-scope images from a bundle-images.yaml manifest as
// JSON for publish/scan tooling.
func cmdImages(args []string) error {
	if len(args) < 1 || args[0] != "list" {
		return fmt.Errorf("usage: distctl images list --file <bundle-images.yaml> [--out <json>]")
	}
	fs := newFlagSet("images list")
	file := fs.String("file", "", "bundle-images.yaml")
	out := fs.String("out", "", "output JSON file (default stdout)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *file == "" {
		return fmt.Errorf("--file is required")
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		return fmt.Errorf("read images file: %w", err)
	}
	var im bundle.ImagesManifest
	if err := yaml.Unmarshal(raw, &im); err != nil {
		return fmt.Errorf("parse images file: %w", err)
	}
	if len(im.Images) == 0 {
		return fmt.Errorf("images file %s lists no images", *file)
	}
	data, err := json.MarshalIndent(im.Images, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if *out == "" {
		fmt.Print(string(data))
		return nil
	}
	if err := writeFile(*out, data); err != nil {
		return err
	}
	return nil
}

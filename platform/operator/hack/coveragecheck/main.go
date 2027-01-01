// Command coveragecheck enforces the per-module line coverage floor, excluding
// generated code (zz_generated.*) and generated manifests.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strings"
)

func main() {
	profile := flag.String("profile", "coverage.out", "Go coverage profile")
	min := flag.Float64("min", 80, "minimum line coverage percentage")
	flag.Parse()

	f, err := os.Open(*profile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open coverage profile: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	total := 0
	covered := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "mode:") || strings.TrimSpace(line) == "" {
			continue
		}
		if strings.Contains(line, "/zz_generated.") || strings.Contains(line, "zz_generated.deepcopy.go") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		var stmts, count int
		if _, err := fmt.Sscanf(fields[1], "%d", &stmts); err != nil {
			continue
		}
		if _, err := fmt.Sscanf(fields[2], "%d", &count); err != nil {
			continue
		}
		total += stmts
		if count > 0 {
			covered += stmts
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "scan coverage profile: %v\n", err)
		os.Exit(1)
	}
	if total == 0 {
		fmt.Fprintln(os.Stderr, "coverage profile contains no statements")
		os.Exit(1)
	}
	pct := 100 * float64(covered) / float64(total)
	fmt.Printf("statement coverage (excluding generated code): %.2f%% (%d/%d), floor %.2f%%\n", pct, covered, total, *min)
	if pct < *min {
		fmt.Fprintf(os.Stderr, "coverage %.2f%% is below the %.2f%% floor\n", pct, *min)
		os.Exit(1)
	}
}

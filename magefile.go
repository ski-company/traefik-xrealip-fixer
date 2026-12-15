//go:build mage
// +build mage

package main

import (
	"fmt"
	"os"
	"os/exec"
)

var Default = All

// All checks the plugin and runs a short Traefik integration test.
func All() error {
	for _, task := range []func() error{InstallDeps, Lint, Test, Vuln, Build, Integration} {
		if err := task(); err != nil {
			return err
		}
	}
	return nil
}

// InstallDeps downloads the Go module dependencies.
func InstallDeps() error { return run("go", "mod", "download") }

// Tidy syncs module dependencies.
func Tidy() error { return run("go", "mod", "tidy") }

// Fmt formats the plugin and Magefile locally.
func Fmt() error {
	return run("gofmt", "-w", "magefile.go", "traefik-xrealip-fixer.go", "internal", "traefik-test/geoip")
}

// Lint checks formatting without modifying the checkout.
func Lint() error {
	files, err := exec.Command("gofmt", "-l", ".").Output()
	if err != nil {
		return err
	}
	if len(files) > 0 {
		return fmt.Errorf("run mage fmt on these files:\n%s", files)
	}
	if err := run("go", "vet", "./..."); err != nil {
		return err
	}
	return run("golangci-lint", "run", "--timeout", "4m")
}

// Test runs all Go tests with the race detector.
func Test() error {
	return runWithEnv([]string{"CGO_ENABLED=1"}, "go", "test", "-race", "./...")
}

// Vuln scans reachable code for known vulnerabilities.
func Vuln() error { return run("govulncheck", "./...") }

// Build checks compilation of the plugin packages.
func Build() error { return run("go", "build", "-trimpath", "./...") }

// Integration verifies all routes with a short k6 run.
func Integration() error { return runK6("1") }

// Benchmark runs Go benchmarks and the full Traefik load test.
func Benchmark() error {
	if err := run("go", "test", "-run", "^$", "-bench=BenchmarkServe", "-benchmem", "./internal/ipfinder"); err != nil {
		return err
	}
	return runK6("0")
}

func compose(args ...string) error {
	return run("docker", append([]string{"compose", "-f", "docker-compose-test.yml", "-f", "traefik-test/compose-mage.yml"}, args...)...)
}

// Clean stops the Docker test environment.
func Clean() error { return compose("down", "--volumes") }

func runK6(smoke string) (err error) {
	defer func() {
		if err != nil {
			_ = compose("logs", "traefik")
		}
		if cleanupErr := Clean(); err == nil {
			err = cleanupErr
		}
	}()
	return compose("--profile", "bench", "run", "--build", "--rm", "-e", "SMOKE="+smoke, "k6")
}

func run(name string, args ...string) error {
	return runWithEnv(nil, name, args...)
}

func runWithEnv(env []string, name string, args ...string) error {
	fmt.Printf(">> %s %v\n", name, args)
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

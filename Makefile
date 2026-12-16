.PHONY: verify test run

# The gate: build, vet, then the tests.
verify:
	go build ./...
	go vet ./...
	go test ./...

test:
	go test ./...

# Run it here, on http://localhost:8081, beside a minecraft-server on :8080.
# Set ADMIN_TOKEN to that server's admin token first. Without it the page
# still shows the plan.
MINECRAFT_ADMIN_URL ?= http://localhost:8080
run:
	PORT=8081 MINECRAFT_ADMIN_URL=$(MINECRAFT_ADMIN_URL) go run .

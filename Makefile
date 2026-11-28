.PHONY: test test-go test-c vectors

BUILD := build

test: test-go test-c

test-go:
	go vet ./...
	go test ./...

# Host builds of the PSP's portable C: Monocypher against the Go-generated
# vectors, and the deck.cfg parser. (The C bench client is exercised by the Go
# test in tools/benchhub.)
HOST_CFLAGS := -std=c99 -O2 -Wall -Wextra -Werror
test-c:
	@mkdir -p $(BUILD)
	$(CC) $(HOST_CFLAGS) -Ipsp/src/monocypher -Itest-vectors \
		psp/tests/host_vectors.c psp/src/monocypher/monocypher.c -o $(BUILD)/host_vectors
	$(BUILD)/host_vectors
	$(CC) $(HOST_CFLAGS) -Ipsp/src psp/tests/host_config.c psp/src/config.c -o $(BUILD)/host_config
	$(BUILD)/host_config

# Build the PSP app (psp/EBOOT.PBP) with the pspdev toolchain image.
.PHONY: psp
psp:
	docker run --rm --platform linux/amd64 -v "$(CURDIR)":/src -w /src/psp pspdev/pspdev make

# Regenerate test-vectors/ after an intended wire change (update docs/PROTOCOL.md too).
vectors:
	go test ./hub/proto -run TestVectors -update

.PHONY: test test-go test-c vectors doctor

BUILD := build

test: test-go test-c

# Checks the toolchain for make test / make psp.
doctor:
	@scripts/doctor.sh

test-go:
	go vet ./...
	go test ./...

# Host builds of the PSP's portable C: the self-test (Monocypher, handshake,
# frames, messages, screen diffs) against the Go-generated vectors, and the
# deck.cfg parser. (The C network clients are exercised against a real hub by
# the Go tests in hub/server and tools/benchhub.)
HOST_CFLAGS := -std=c99 -D_POSIX_C_SOURCE=200809L -O2 -Wall -Wextra -Werror
PSP_PORTABLE := psp/src/proto.c psp/src/screen.c psp/src/rng.c psp/src/selftest.c psp/src/monocypher/monocypher.c
test-c:
	@mkdir -p $(BUILD)
	$(CC) $(HOST_CFLAGS) -Ipsp/src -Ipsp/src/monocypher -Itest-vectors \
		psp/tests/host_selftest.c $(PSP_PORTABLE) -o $(BUILD)/host_selftest
	$(BUILD)/host_selftest
	$(CC) $(HOST_CFLAGS) -Ipsp/src psp/tests/host_render.c psp/src/render.c psp/src/ui.c psp/src/font.c \
		psp/src/screen.c -o $(BUILD)/host_render
	$(BUILD)/host_render
	$(CC) $(HOST_CFLAGS) -Ipsp/src psp/tests/host_input.c psp/src/kbd.c psp/src/lineedit.c psp/src/ui.c \
		psp/src/render.c psp/src/font.c psp/src/screen.c -o $(BUILD)/host_input
	$(BUILD)/host_input
	$(CC) $(HOST_CFLAGS) -Ipsp/src psp/tests/host_config.c psp/src/config.c -o $(BUILD)/host_config
	$(BUILD)/host_config

# Build the PSP app (psp/EBOOT.PBP) with the pspdev toolchain image.
.PHONY: psp
psp:
	docker run --rm --platform linux/amd64 -v "$(CURDIR)":/src -w /src/psp pspdev/pspdev make

# Regenerate test-vectors/ after an intended wire change (update docs/PROTOCOL.md too).
vectors:
	go test ./hub/proto -run TestVectors -update

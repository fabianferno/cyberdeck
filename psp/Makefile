# PSP build. Run from the repo root with `make psp` (uses the pspdev Docker image),
# or here with the pspdev toolchain on PATH.
TARGET = deck
OBJS = src/main.o src/proto.o src/bench.o src/net_tcp.o src/config.o src/rng.o src/screen.o \
       src/selftest.o src/render.o src/ui.o src/font.o src/kbd.o src/lineedit.o src/termclient.o src/agentsclient.o \
       src/monocypher/monocypher.o

CFLAGS = -O2 -G0 -std=gnu99 -Wall -Wextra -Werror -Isrc/monocypher -I../test-vectors
LIBS = -lpsppower -lpspwlan -lpsprtc

BUILD_PRX = 1
EXTRA_TARGETS = EBOOT.PBP
PSP_EBOOT_TITLE = Deck

PSPSDK = $(shell psp-config --pspsdk-path)
include $(PSPSDK)/lib/build.mak

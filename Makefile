.PHONY: all rcpud tlssrv_o9 clean test install drawsrv execfs p9encode wlpattern

DT=/home/scott/Repo/drawterm
INCS=-I$(DT)/include -I$(DT)
LIBS=-Wl,--start-group $(DT)/libsec/libsec.a $(DT)/libauthsrv/libauthsrv.a $(DT)/libmp/libmp.a $(DT)/libc/libc.a $(DT)/libmachdep.a -Wl,--end-group -lm -lpthread

all: rcpud tlssrv_o9

rcpud:
	@echo "Building rcpud..."
	@mkdir -p bin
	go build -tags rcpud -o bin/rcpud ./cmd/rcpud

drawsrv:
	@echo "Building drawsrv (see ~/Repo/drawsrv)..."
	cd ~/Repo/drawsrv && go build -o /home/scott/Repo/rcpud/bin/drawsrv ./cmd/drawsrv

tlssrv_o9: tlssrv_o9.c stubs_o9.c
	@echo "Building tlssrv_o9..."
	gcc -O2 $(INCS) -o bin/tlssrv_o9 tlssrv_o9.c stubs_o9.c $(LIBS) 2>/dev/null || \
	gcc -O2 $(INCS) -o bin/tlssrv_o9 tlssrv_o9.c stubs_o9.c $(LIBS)

test: execfs
	@echo "Running tests..."
	go test -tags rcpud -count=1 ./cmd/rcpud/ ./internal/... ./pkg/...

wlpattern:
	@echo "Building wlpattern (Wayland test client)..."
	@mkdir -p bin
	wayland-scanner client-header /usr/share/wayland-protocols/stable/xdg-shell/xdg-shell.xml /tmp/xdg-shell-client.h
	wayland-scanner private-code /usr/share/wayland-protocols/stable/xdg-shell/xdg-shell.xml /tmp/xdg-shell-protocol.c
	cc -O2 -I/tmp -o bin/wlpattern util/wlpattern/wlpattern.c /tmp/xdg-shell-protocol.c \
		$(shell pkg-config --cflags --libs wayland-client)

p9encode:
	@echo "Building p9encode..."
	@mkdir -p bin
	go build -o bin/p9encode ./cmd/p9encode

execfs:
	@echo "Building execfs (portable, for Linux testing)..."
	@mkdir -p bin
	9c -I/usr/local/plan9/include -DEXECFS_PORTABLE -o bin/execfs.o execfs/execfs.c
	9l -o bin/execfs bin/execfs.o

clean:
	@echo "Cleaning..."
	rm -rf bin/

install:
	@echo "rcpud is at bin/rcpud"

help:
	@echo "rcpud Build System"
	@echo ""
	@echo "Targets:"
	@echo "  all         - Build rcpud + l9term + tlssrv_o9 (default)"
	@echo "  rcpud       - Build master namespace server"
	@echo "  drawsrv     - Build draw protocol server (from ~/Repo/drawsrv)"
	@echo "  tlssrv_o9   - Build TLS server helper (C)"
	@echo "  execfs      - Build the 9front-side exec service (portable test build)"
	@echo "  p9encode    - Build the frame-to-/dev/draw stream tool"
	@echo "  test        - Run tests"
	@echo "  clean       - Remove built binaries"
	@echo "  install     - Run rcpud directly"
	@echo ""
	@echo "Manual builds:"
	@echo "  go build -tags rcpud -o bin/rcpud ./cmd/rcpud"
	@echo "  cd ~/Repo/drawsrv && go build ./cmd/drawsrv"

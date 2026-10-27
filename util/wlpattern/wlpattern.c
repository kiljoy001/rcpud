/*
 * wlpattern - the smallest useful Wayland client.
 *
 * Exists to give a headless compositor something to composite: one
 * xdg_toplevel with a wl_shm buffer holding a pattern whose colours and
 * layout are known, so the result can be checked by eye or by pixel test.
 *
 * Build:
 *   wayland-scanner client-header /usr/share/wayland-protocols/stable/xdg-shell/xdg-shell.xml xdg-shell-client.h
 *   wayland-scanner private-code  /usr/share/wayland-protocols/stable/xdg-shell/xdg-shell.xml xdg-shell-protocol.c
 *   cc -o wlpattern wlpattern.c xdg-shell-protocol.c \
 *      $(pkg-config --cflags --libs wayland-client) -lrt
 *
 * Usage: WAYLAND_DISPLAY=wayland-1 ./wlpattern [seconds]
 */

#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <fcntl.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <time.h>
#include <poll.h>

#include <wayland-client.h>
#include "xdg-shell-client.h"

static struct wl_display *dpy;
static struct wl_compositor *compositor;
static struct wl_shm *shm;
static struct xdg_wm_base *wm_base;
static struct wl_surface *surface;
static struct xdg_surface *xdg_surface;
static struct xdg_toplevel *toplevel;

static int W = 320, H = 240;
static int configured;

static void
wm_ping(void *data, struct xdg_wm_base *wm, uint32_t serial)
{
	(void)data;
	xdg_wm_base_pong(wm, serial);
}

static const struct xdg_wm_base_listener wm_listener = {
	.ping = wm_ping,
};

static void
surface_configure(void *data, struct xdg_surface *s, uint32_t serial)
{
	(void)data;
	xdg_surface_ack_configure(s, serial);
	configured = 1;
}

static const struct xdg_surface_listener surface_listener = {
	.configure = surface_configure,
};

static void
toplevel_configure(void *data, struct xdg_toplevel *t, int32_t w, int32_t h,
                   struct wl_array *states)
{
	(void)data; (void)t; (void)states;
	if (w > 0 && h > 0) {
		W = w;
		H = h;
	}
}

static void
toplevel_close(void *data, struct xdg_toplevel *t)
{
	(void)data; (void)t;
	exit(0);
}

static const struct xdg_toplevel_listener toplevel_listener = {
	.configure = toplevel_configure,
	.close = toplevel_close,
};

static void
reg_global(void *data, struct wl_registry *reg, uint32_t name,
           const char *iface, uint32_t version)
{
	(void)data; (void)version;
	if (strcmp(iface, "wl_compositor") == 0)
		compositor = wl_registry_bind(reg, name, &wl_compositor_interface, 4);
	else if (strcmp(iface, "wl_shm") == 0)
		shm = wl_registry_bind(reg, name, &wl_shm_interface, 1);
	else if (strcmp(iface, "xdg_wm_base") == 0) {
		wm_base = wl_registry_bind(reg, name, &xdg_wm_base_interface, 1);
		xdg_wm_base_add_listener(wm_base, &wm_listener, NULL);
	}
}

static void
reg_remove(void *data, struct wl_registry *reg, uint32_t name)
{
	(void)data; (void)reg; (void)name;
}

static const struct wl_registry_listener registry_listener = {
	.global = reg_global,
	.global_remove = reg_remove,
};

/* fill draws a 320x240 pattern in XRGB8888 (0x00RRGGBB). */
static void
fill(uint32_t *p, int w, int h)
{
	for (int y = 0; y < h; y++) {
		for (int x = 0; x < w; x++) {
			uint32_t c = 0x00C02020;      /* red field */
			/* blue right half */
			if (x >= w/2)
				c = 0x002020C0;
			/* green square, top left */
			if (x >= w/8 && x < w/8 + w/4 && y >= h/8 && y < h/8 + h/4)
				c = 0x0020C020;
			/* white stripe with dark blocks: text-like */
			if (y >= h*3/4 && y < h*3/4 + 16) {
				c = 0x00F0F0F0;
				if ((x / 6) % 2 == 0)
					c = 0x00101010;
			}
			p[y*w + x] = c;
		}
	}
}

static struct wl_buffer *
make_buffer(int w, int h)
{
	int stride = w * 4;
	int size = stride * h;
	int fd = memfd_create("wlpattern", MFD_CLOEXEC);
	if (fd < 0) {
		perror("memfd_create");
		exit(1);
	}
	if (ftruncate(fd, size) < 0) {
		perror("ftruncate");
		exit(1);
	}
	uint32_t *p = mmap(NULL, size, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED) {
		perror("mmap");
		exit(1);
	}
	fill(p, w, h);

	struct wl_shm_pool *pool = wl_shm_create_pool(shm, fd, size);
	struct wl_buffer *buf = wl_shm_pool_create_buffer(pool, 0, w, h, stride,
	                                                  WL_SHM_FORMAT_XRGB8888);
	wl_shm_pool_destroy(pool);
	munmap(p, size);
	close(fd);
	return buf;
}

int
main(int argc, char **argv)
{
	int seconds = argc > 1 ? atoi(argv[1]) : 10;

	dpy = wl_display_connect(NULL);
	if (dpy == NULL) {
		fprintf(stderr, "wlpattern: cannot connect to Wayland display\n");
		return 1;
	}

	struct wl_registry *reg = wl_display_get_registry(dpy);
	wl_registry_add_listener(reg, &registry_listener, NULL);
	wl_display_roundtrip(dpy);

	if (compositor == NULL || shm == NULL || wm_base == NULL) {
		fprintf(stderr, "wlpattern: missing globals (compositor=%p shm=%p wm=%p)\n",
		        (void*)compositor, (void*)shm, (void*)wm_base);
		return 1;
	}

	surface = wl_compositor_create_surface(compositor);
	xdg_surface = xdg_wm_base_get_xdg_surface(wm_base, surface);
	xdg_surface_add_listener(xdg_surface, &surface_listener, NULL);
	toplevel = xdg_surface_get_toplevel(xdg_surface);
	xdg_toplevel_add_listener(toplevel, &toplevel_listener, NULL);
	xdg_toplevel_set_title(toplevel, "wlpattern");
	wl_surface_commit(surface);

	struct wl_buffer *buf = NULL;
	int presented = 0;

	time_t end = time(NULL) + seconds;
	while (time(NULL) < end) {
		if (configured && !presented) {
			buf = make_buffer(W, H);
			wl_surface_attach(surface, buf, 0, 0);
			wl_surface_damage_buffer(surface, 0, 0, W, H);
			wl_surface_commit(surface);
			configured = 0;
			presented = 1;
			fprintf(stderr, "wlpattern: committed %dx%d\n", W, H);
		}
		while (wl_display_prepare_read(dpy) != 0) {
			if (wl_display_dispatch_pending(dpy) < 0)
				goto out;
		}
		wl_display_flush(dpy);
		struct pollfd pfd = {
			.fd = wl_display_get_fd(dpy),
			.events = POLLIN,
		};
		if (poll(&pfd, 1, 200) > 0)
			wl_display_read_events(dpy);
		else
			wl_display_cancel_read(dpy);
		if (wl_display_dispatch_pending(dpy) < 0)
			break;
	}
out:

	fprintf(stderr, "wlpattern: presented %dx%d\n", W, H);
	return 0;
}

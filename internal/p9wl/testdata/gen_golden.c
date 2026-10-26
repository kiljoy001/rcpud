/*
 * gen_golden.c - regenerate the golden vectors in compress_test.go from the
 * reference implementation.
 *
 *	p9wl$ git clone https://github.com/maksym-radziwill/p9wl
 *	p9wl$ gcc -O2 -I. -Idraw -o gen gen_golden.c draw/compress.c -lpthread
 *	p9wl$ ./gen > golden.txt
 *
 * compress.c calls parallel_for only from compress_tiles_parallel, which this
 * harness does not use, so a stub is enough to link.
 */
#include <stdio.h>
#include <string.h>
#include <stdint.h>
#include "compress.h"

int parallel_for(int count, void (*fn)(void*,int), void *ctx) {
    (void)count; (void)fn; (void)ctx;
    return 0;
}

static void emit(const char *name, uint32_t *px, int stride, int w, int h) {
    uint8_t out[4096];
    int n = compress_tile_direct(out, sizeof out, px, stride, 0, 0, w, h);
    printf("%s %d ", name, n);
    for (int i = 0; i < n; i++) printf("%02x", out[i]);
    printf("\n");
}

static uint32_t rnd(uint32_t *s) {
    *s = *s * 1664525u + 1013904223u;
    return *s;
}

int main(void) {
    uint32_t px[16*16];
    memset(px, 0, sizeof px);
    emit("zero", px, 16, 16, 16);

    for (int i = 0; i < 16*16; i++) px[i] = 0xFF204060;
    emit("solid", px, 16, 16, 16);

    for (int i = 0; i < 16*16; i++) px[i] = 0xFFF0F0F0;
    for (int y = 2; y < 14; y += 4)
        for (int x = 1; x < 15; x += 2) px[y*16+x] = 0xFF101010;
    emit("text", px, 16, 16, 16);

    for (int y = 0; y < 16; y++)
        for (int x = 0; x < 16; x++)
            px[y*16+x] = 0xFF000000 | (uint32_t)(y*16) | ((uint32_t)(y*16)<<8);
    emit("gradient", px, 16, 16, 16);

    uint32_t s = 12345;
    for (int i = 0; i < 16*16; i++) px[i] = 0xFF000000 | (rnd(&s) & 0xFFFFFF);
    emit("random", px, 16, 16, 16);

    for (int y = 0; y < 16; y++)
        for (int x = 0; x < 16; x++)
            px[y*16+x] = 0xFF000000 | (uint32_t)(((y/2)*37 + x*3) & 0xFF)
                       | (uint32_t)((((y/2)*37 + x*3) & 0xFF)<<8);
    emit("rows", px, 16, 16, 16);

    for (int i = 0; i < 16*16; i++) px[i] = 0xFF202020;
    px[5*16+7] = 0xFF00FF00;
    emit("single", px, 16, 16, 16);
    return 0;
}

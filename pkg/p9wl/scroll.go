package p9wl

import "math"

// Scroll detection by phase correlation, ported from p9wl's
// draw/phase_correlate.c.
//
// A translation of an image multiplies its Fourier transform by a complex
// phase. The cross-power spectrum of two frames, normalised to unit magnitude,
// therefore has an inverse transform that peaks at the translation. This is
// robust to the noise that a real scroll carries, which point sampling is not.
//
// Unlike p9wl this uses the region at its own power-of-two size instead of
// resampling it to a fixed 256x256, so the recovered shift is in screen
// pixels.

// FFTSize is the maximum region edge accepted by DetectShift.
const FFTSize = 256

// Hann window, precomputed for the largest supported size.
var hann = func() []float64 {
	h := make([]float64, FFTSize)
	for i := range h {
		h[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(FFTSize-1)))
	}
	return h
}()

// DetectShift returns the translation from prev to cur over r, searching at
// most maxShift pixels in each direction. ok is false when the region is too
// small, too large, or has no motion.
//
// The returned shift is the offset of the content: if cur contains prev moved
// right by 3 and down by 2, DetectShift returns (3, 2).
func DetectShift(cur, prev *Frame, r Rect, maxShift int) (dx, dy int, ok bool) {
	rw, rh := r.MaxX-r.MinX, r.MaxY-r.MinY
	if rw < 16 || rh < 16 || rw > FFTSize || rh > FFTSize {
		return 0, 0, false
	}
	if maxShift > rw/2 {
		maxShift = rw / 2
	}
	if maxShift > rh/2 {
		maxShift = rh / 2
	}
	if maxShift < 1 {
		maxShift = 1
	}

	n := 1
	for n < rw || n < rh {
		n *= 2
	}

	a := make([]complex128, n*n)
	b := make([]complex128, n*n)
	windowRegion(a, cur, r, n)
	windowRegion(b, prev, r, n)

	fft2(a, n)
	fft2(b, n)

	// Cross-power spectrum: F(cur) * conj(F(prev)), normalised.
	for i := range a {
		re := real(a[i])*real(b[i]) + imag(a[i])*imag(b[i])
		im := imag(a[i])*real(b[i]) - real(a[i])*imag(b[i])
		mag := math.Hypot(re, im)
		if mag > 1e-10 {
			a[i] = complex(re/mag, im/mag)
		} else {
			a[i] = 0
		}
	}

	ifft2(a, n)

	best := math.Inf(-1)
	bx, by := 0, 0
	for y := -maxShift; y <= maxShift; y++ {
		for x := -maxShift; x <= maxShift; x++ {
			v := real(a[((y+n)%n)*n+(x+n)%n])
			if v > best {
				best, bx, by = v, x, y
			}
		}
	}
	return bx, by, bx != 0 || by != 0
}

// windowRegion copies the grey level of a region into a zero-padded n*n
// complex buffer, multiplied by a Hann window to reduce edge wrap-around.
func windowRegion(dst []complex128, f *Frame, r Rect, n int) {
	rw, rh := r.MaxX-r.MinX, r.MaxY-r.MinY
	stride := f.W * 4
	for y := 0; y < rh; y++ {
		wy := hann[y*FFTSize/rh]
		row := (r.MinY + y) * stride
		for x := 0; x < rw; x++ {
			i := row + (r.MinX+x)*4
			// XRGB32 is little-endian in memory: B, G, R, A.
			g := 0.299*float64(f.Pix[i+2]) + 0.587*float64(f.Pix[i+1]) + 0.114*float64(f.Pix[i])
			dst[y*n+x] = complex(g*wy*hann[x*FFTSize/rw], 0)
		}
	}
}

// fft2 transforms in place: rows, then columns.
func fft2(a []complex128, n int) {
	row := make([]complex128, n)
	for y := 0; y < n; y++ {
		copy(row, a[y*n:(y+1)*n])
		fft(row)
		copy(a[y*n:(y+1)*n], row)
	}
	col := make([]complex128, n)
	for x := 0; x < n; x++ {
		for y := 0; y < n; y++ {
			col[y] = a[y*n+x]
		}
		fft(col)
		for y := 0; y < n; y++ {
			a[y*n+x] = col[y]
		}
	}
}

func ifft2(a []complex128, n int) {
	for i := range a {
		a[i] = complex(real(a[i]), -imag(a[i]))
	}
	fft2(a, n)
	scale := 1 / float64(n*n)
	for i := range a {
		a[i] = complex(real(a[i])*scale, -imag(a[i])*scale)
	}
}

// fft is an in-place iterative radix-2 FFT. len(a) must be a power of two.
func fft(a []complex128) {
	n := len(a)
	if n <= 1 {
		return
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for length := 2; length <= n; length <<= 1 {
		ang := -2 * math.Pi / float64(length)
		wlen := complex(math.Cos(ang), math.Sin(ang))
		for i := 0; i < n; i += length {
			w := complex(1, 0)
			for j := 0; j < length/2; j++ {
				u := a[i+j]
				v := a[i+j+length/2] * w
				a[i+j] = u + v
				a[i+j+length/2] = u - v
				w *= wlen
			}
		}
	}
}

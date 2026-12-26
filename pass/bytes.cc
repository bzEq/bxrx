// Copyright (c) 2023 Kai Luo <gluokai@gmail.com>. All rights reserved.

#include <algorithm>
#include <cstring>
#include <stddef.h>
#include <stdint.h>

// Load/store a uint64_t through memcpy so unaligned buffers are valid.
// reinterpret_cast<uint64_t *> on a byte pointer whose address is not a
// multiple of sizeof(uint64_t) is undefined behaviour, and Go slices
// (including sub-slices) do not guarantee such alignment.
static uint64_t load64(const uint8_t *__restrict__ p) {
  uint64_t v;
  std::memcpy(&v, p, sizeof(v));
  return v;
}

static void store64(uint8_t *__restrict__ p, uint64_t v) {
  std::memcpy(p, &v, sizeof(v));
}

extern "C" {

void ByteSwap(uint8_t *__restrict__ dst, const uint8_t *__restrict__ src,
              size_t len) {
  static constexpr size_t n = sizeof(uint64_t);
  const size_t m = len / n;
  const size_t r = m * n;
  for (size_t i = 0; i < m; ++i)
    store64(dst + i * n, __builtin_bswap64(load64(src + (m - 1 - i) * n)));
  for (size_t i = 0; i < len - r; ++i)
    dst[r + i] = src[len - 1 - i];
}

void ByteSwapInPlace(uint8_t *__restrict__ buf, size_t len) {
  static constexpr size_t n = sizeof(uint64_t);
  const size_t m = len / n;
  const size_t r = m * n;
  // Reverse the order of the 8-byte blocks, swapping pairs via memcpy
  // instead of reversing a uint64_t array.
  uint8_t tmp[n];
  for (size_t i = 0; i < m / 2; ++i) {
    std::memcpy(tmp, buf + i * n, n);
    std::memcpy(buf + i * n, buf + (m - 1 - i) * n, n);
    std::memcpy(buf + (m - 1 - i) * n, tmp, n);
  }
  for (size_t i = 0; i < m; ++i)
    store64(buf + i * n, __builtin_bswap64(load64(buf + i * n)));
  std::reverse(buf + r, buf + len);
}

}

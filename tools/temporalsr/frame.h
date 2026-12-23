#pragma once
#include <stdint.h>
#include <stddef.h>

// Binary layout of gpu/fsr3.Frame. The command is borrowed only while
// recording. A null command releases state after the queue fence.
struct Frame {
    uint64_t state, gpu, device, command;
    uint64_t images[5]; // linear colour, finite depth, UV motion, result, unused
    uint64_t index, completed;
    uint32_t width, height, outWidth, outHeight, reset, generate;
    float jitterX, jitterY, nearZ, farZ, fov, elapsed;
    float eye[3], up[3], right[3], forward[3];
};
static_assert(sizeof(Frame) == 184);
static_assert(offsetof(Frame, images) == 32 && offsetof(Frame, width) == 88);
static_assert(offsetof(Frame, jitterX) == 112 && offsetof(Frame, eye) == 136);
#ifdef _WIN32
#define EXPORT extern "C" __declspec(dllexport)
#else
#define EXPORT extern "C" __attribute__((visibility("default")))
#endif

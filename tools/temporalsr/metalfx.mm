#import <Foundation/Foundation.h>
#import <Metal/Metal.h>
#import <MetalFX/MetalFX.h>
#include "frame.h"

EXPORT int trogon_metalfx(Frame* f, uint64_t size, uint64_t) {
    if (!f || size!=sizeof(Frame)) return -1001;
    @autoreleasepool {
        if (!f->command) {
            if (f->state) CFRelease((CFTypeRef)f->state);
            f->state = 0;
            return 0;
        }
        id<MTLDevice> device = (__bridge id<MTLDevice>)(void*)f->device;
        id<MTLCommandBuffer> command = (__bridge id<MTLCommandBuffer>)(void*)f->command;
        id<MTLFXTemporalScaler> scaler = (__bridge id<MTLFXTemporalScaler>)(void*)f->state;
        if (!scaler) {
            if (![MTLFXTemporalScalerDescriptor supportsDevice:device]) return -1020;
            auto* d = [MTLFXTemporalScalerDescriptor new];
            d.inputWidth = f->width;
            d.inputHeight = f->height;
            d.outputWidth = f->outWidth;
            d.outputHeight = f->outHeight;
            d.colorTextureFormat = MTLPixelFormatRGBA16Float;
            d.depthTextureFormat = MTLPixelFormatR32Float;
            d.motionTextureFormat = MTLPixelFormatRG16Float;
            d.outputTextureFormat = MTLPixelFormatRGBA16Float;
            d.autoExposureEnabled = YES;
            scaler = [d newTemporalScalerWithDevice:device];
            if (!scaler) return -1021;
            f->state = (uint64_t)(__bridge_retained void*)scaler;
        }
        scaler.colorTexture = (__bridge id<MTLTexture>)(void*)f->images[0];
        scaler.depthTexture = (__bridge id<MTLTexture>)(void*)f->images[1];
        scaler.motionTexture = (__bridge id<MTLTexture>)(void*)f->images[2];
        scaler.outputTexture = (__bridge id<MTLTexture>)(void*)f->images[3];
        scaler.inputContentWidth = f->width;
        scaler.inputContentHeight = f->height;
        scaler.motionVectorScaleX = f->width;
        scaler.motionVectorScaleY = f->height;
        scaler.jitterOffsetX = f->jitterX;
        scaler.jitterOffsetY = f->jitterY;
        scaler.depthReversed = NO;
        scaler.reset = f->reset != 0;
        [scaler encodeToCommandBuffer:command];
        return 0;
    }
}

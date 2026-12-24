// Optional Linux x86-64 provider. Built separately from the Go engine.
// All input images are owned by the application. No queue submission here.
#include <usvk_framegen.h>
#include <usvk_upscaler.h>
#include <array>
#include <cstdint>
#include <cstring>
#include <new>

namespace {
struct Instance {
    VkDevice device{};
    UsVkUpscalerContext *up{};
    UsVkFrameGenContext *fg{};
    UsVkImage images[5]{};

    ~Instance() {
        if (fg) usvkFrameGenDestroy(fg);
        if (up) usvkUpscalerDestroy(up);
        for (auto &i : images) if (i.view) vkDestroyImageView(device,i.view,nullptr);
    }
};

// Flat C ABI shared with internal/fsr3. All pointers are borrowed except state.
struct Frame {
    Instance *state;
    VkPhysicalDevice gpu;
    VkDevice device;
    VkCommandBuffer command;
    VkImage storage[5]; // perceptual colour, depth, velocity, upscale, midpoint
    uint64_t index, completed;
    uint32_t width, height, outWidth, outHeight;
    uint32_t reset, generate;
    float jitterX, jitterY, nearZ, farZ, fov, elapsed;
    float eye[3], up[3], right[3], forward[3];
};
static_assert(sizeof(Frame)==184);

int initialize(Frame &f) {
    VkPhysicalDeviceFeatures features{};
    vkGetPhysicalDeviceFeatures(f.gpu,&features);
    if (f.generate && !features.shaderStorageImageReadWithoutFormat) return -201;
    Instance *s = new(std::nothrow) Instance;
    if (!s) return -1;
    f.state=s;
    s->device=f.device;
    UsVkUpscalerCreateInfo ci{};
    ci.physicalDevice=f.gpu;
    ci.device=f.device;
    ci.scaler=USVK_SCALER_FSR3;
    ci.quality=USVK_QUALITY_QUALITY;
    ci.maxRenderExtent={f.width,f.height};
    ci.maxOutputExtent={f.outWidth,f.outHeight};
    ci.colorFormat=VK_FORMAT_R16G16B16A16_SFLOAT;
    ci.frameSlots=3;
    if (auto err=usvkUpscalerCreate(&ci,&s->up)) return -100+err;
    UsVkUpscalerStatus status{};
    if (usvkUpscalerGetStatus(s->up,&status)!=USVK_OK || !status.ready ||
        status.activeScaler!=USVK_SCALER_FSR3 || status.usedFallback) return -110;
    if (f.generate) {
        UsVkFrameGenCreateInfo fg{};
        fg.physicalDevice=f.gpu;
        fg.device=f.device;
        fg.maxRenderWidth=f.width;
        fg.maxRenderHeight=f.height;
        fg.displayWidth=f.outWidth;
        fg.displayHeight=f.outHeight;
        fg.colorFormat=ci.colorFormat;
        fg.backend=USVK_FRAMEGEN_BACKEND_FSR3;
        if (auto err=usvkFrameGenCreate(&fg,&s->fg)) return -200+err;
    }
    for (unsigned n=0; n<(f.generate?5u:4u); n++) {
        auto &im=s->images[n];
        im.image=f.storage[n];
        im.vkFormat=n==1 ? VK_FORMAT_R32_SFLOAT : ci.colorFormat;
        im.format=usvkVkFormatToSurfaceFormat(im.vkFormat);
        im.extent=n<3?ci.maxRenderExtent:ci.maxOutputExtent;
        im.mipLevels=1;
        im.layout=USVK_IMAGE_LAYOUT_GENERAL;
        VkImageViewCreateInfo vi{VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO};
        vi.viewType=VK_IMAGE_VIEW_TYPE_2D;
        vi.image=im.image;
        vi.format=im.vkFormat;
        vi.subresourceRange={VK_IMAGE_ASPECT_COLOR_BIT,0,1,0,1};
        if (vkCreateImageView(f.device,&vi,nullptr,&im.view)!=VK_SUCCESS) return -300-n;
    }
    return 0;
}

UsVkFrameGenImage input(const UsVkImage &im) {
    return {im.image,im.vkFormat,im.extent.width,im.extent.height,VK_IMAGE_LAYOUT_GENERAL,
        VK_IMAGE_USAGE_STORAGE_BIT|VK_IMAGE_USAGE_SAMPLED_BIT|VK_IMAGE_USAGE_TRANSFER_SRC_BIT};
}

void synchronize(VkCommandBuffer cb) {
    VkMemoryBarrier b{VK_STRUCTURE_TYPE_MEMORY_BARRIER};
    b.srcAccessMask=VK_ACCESS_MEMORY_WRITE_BIT;
    b.dstAccessMask=VK_ACCESS_MEMORY_READ_BIT|VK_ACCESS_MEMORY_WRITE_BIT;
    vkCmdPipelineBarrier(cb,VK_PIPELINE_STAGE_ALL_COMMANDS_BIT,VK_PIPELINE_STAGE_ALL_COMMANDS_BIT,
        0,1,&b,0,nullptr,0,nullptr);
}

int dispatch(Frame &f) {
    if (!f.command) {
        delete f.state;
        f.state=nullptr;
        return 0;
    }
    if (!f.state) {
        int rc=initialize(f);
        if (rc) return rc;
    }
    auto &s=*f.state;
    if (f.device!=s.device) return -2;
    for (unsigned i=0; i<5; ++i) if(f.storage[i]!=s.images[i].image) return -3;
    if (f.completed) {
        if (usvkUpscalerRetireFrame(s.up,f.completed)!=USVK_OK) return -4;
        if (s.fg && usvkFrameGenRetireFrame(s.fg,f.completed)!=USVK_OK) return -5;
    }
    synchronize(f.command);
    UsVkUpscalerDispatchDesc u{};
    u.commandBuffer=f.command;
    u.frameIndex=f.index;
    u.frameSlot=(f.index-1)%3;
    u.color=s.images[0];
    u.depth=s.images[1];
    u.motionVectors=s.images[2];
    u.output=s.images[3];
    u.renderSize=u.color.extent;
    u.outputSize=u.output.extent;
    u.jitterOffset={f.jitterX,f.jitterY};
    u.motionVectorScale={float(f.width),float(f.height)};
    u.reset=f.reset;
    u.cameraNear=f.nearZ;
    u.cameraFar=f.farZ;
    u.cameraFovVerticalRadians=f.fov;
    u.viewSpaceToMeters=1.f;
    u.preExposure=1.f;
    u.frameTimeMilliseconds=f.elapsed;
    if (auto err=usvkUpscalerDispatch(s.up,&u)) return -400+err;
    synchronize(f.command);
    if (!s.fg) return 0;

    UsVkFrameGenPrepareDesc p{};
    p.commandBuffer=f.command;
    p.frameIndex=f.index;
    p.renderWidth=f.width;
    p.renderHeight=f.height;
    p.jitterOffsetX=f.jitterX;
    p.jitterOffsetY=f.jitterY;
    p.motionVectorScaleX=float(f.width);
    p.motionVectorScaleY=float(f.height);
    p.frameTimeMilliseconds=f.elapsed;
    p.cameraNear=f.nearZ;
    p.cameraFar=f.farZ;
    p.viewSpaceToMeters=1.f;
    p.cameraVerticalFovRadians=f.fov;
    std::memcpy(p.cameraPosition,f.eye,sizeof f.eye);
    std::memcpy(p.cameraUp,f.up,sizeof f.up);
    std::memcpy(p.cameraRight,f.right,sizeof f.right);
    std::memcpy(p.cameraForward,f.forward,sizeof f.forward);
    p.transferFunction=USVK_FRAMEGEN_TRANSFER_SRGB;
    p.maxLuminance=100.f;
    p.reset=f.reset;
    p.color=input(u.output);
    p.depth=input(u.depth);
    p.motionVectors=input(u.motionVectors);
    if (auto err=usvkFrameGenPrepare(s.fg,&p)) return -500+err;

    UsVkFrameGenDispatchDesc g{};
    g.commandBuffer=f.command;
    g.frameIndex=f.index;
    g.displayWidth=g.interpolationWidth=f.outWidth;
    g.displayHeight=g.interpolationHeight=f.outHeight;
    g.frameTimeMilliseconds=f.elapsed;
    g.cameraNear=f.nearZ;
    g.cameraFar=f.farZ;
    g.viewSpaceToMeters=1.f;
    g.cameraVerticalFovRadians=f.fov;
    g.transferFunction=p.transferFunction;
    g.maxLuminance=p.maxLuminance;
    g.reset=f.reset;
    g.color=p.color;
    g.output=input(s.images[4]);
    if (auto err=usvkFrameGenDispatch(s.fg,&g)) return -600+err;
    synchronize(f.command);
    return 0;
}
}

extern "C" __attribute__((visibility("default"))) int trogon_fsr3(Frame *f, size_t bytes) noexcept {
    if (!f || bytes!=sizeof(Frame)) return -10;
    try { return dispatch(*f); }
    catch (...) { return -11; }
}

// The pinned bridge can issue consecutive clear jobs for an internal
// history image on reset. Its layout helper skips transitions when the
// layout stays TRANSFER_DST_OPTIMAL. Order these writes explicitly. The
// linker wraps only references in this shared object, never the host.
extern "C" VKAPI_ATTR void VKAPI_CALL __real_vkCmdClearColorImage(
    VkCommandBuffer, VkImage, VkImageLayout, const VkClearColorValue*,
    uint32_t, const VkImageSubresourceRange*);

extern "C" VKAPI_ATTR void VKAPI_CALL __wrap_vkCmdClearColorImage(
    VkCommandBuffer command, VkImage image, VkImageLayout layout,
    const VkClearColorValue* color, uint32_t count, const VkImageSubresourceRange* ranges) {
    VkMemoryBarrier barrier{VK_STRUCTURE_TYPE_MEMORY_BARRIER};
    barrier.srcAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
    barrier.dstAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
    vkCmdPipelineBarrier(command, VK_PIPELINE_STAGE_TRANSFER_BIT,
        VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 1, &barrier, 0, nullptr, 0, nullptr);
    __real_vkCmdClearColorImage(command, image, layout, color, count, ranges);
}

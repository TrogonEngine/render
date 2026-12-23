#include "vulkan.hpp"
#include <xess_vk.h>
#include <algorithm>
#include <cstring>
#include <vector>

namespace {
#define XESS(call) do { auto status=(call); if (status<XESS_RESULT_SUCCESS) return int(status); } while (0)

struct XeSS : Images {
    xess_context_handle_t context{};

    int init(const Frame& f, VkInstance instance) {
        XESS(xessVKCreateContext(instance,(VkPhysicalDevice)f.gpu,device,&context));
        xess_vk_init_params_t p{};
        p.outputResolution = {f.outWidth,f.outHeight};
        p.initFlags = XESS_INIT_FLAG_LDR_INPUT_COLOR;
        p.creationNodeMask = p.visibleNodeMask = 1;
        // Select the highest supported preset covering this exact extent.
        for (auto q : {XESS_QUALITY_SETTING_AA, XESS_QUALITY_SETTING_ULTRA_QUALITY_PLUS,
                       XESS_QUALITY_SETTING_ULTRA_QUALITY, XESS_QUALITY_SETTING_QUALITY,
                       XESS_QUALITY_SETTING_BALANCED, XESS_QUALITY_SETTING_PERFORMANCE,
                       XESS_QUALITY_SETTING_ULTRA_PERFORMANCE}) {
            xess_2d_t optimal{}, lo{}, hi{};
            if (xessGetOptimalInputResolution(context,&p.outputResolution,q,&optimal,&lo,&hi)<0) continue;
            if (f.width<lo.x || f.height<lo.y || f.width>hi.x || f.height>hi.y) continue;
            p.qualitySetting = q;
            XESS(xessVKInit(context,&p));
            XESS(xessSetVelocityScale(context,float(f.width),float(f.height)));
            return 0;
        }
        return -1010;
    }
    int execute(const Frame& f) {
        auto input = [&](int i) {
            return xess_vk_image_view_info{views[i],images[i],range,formats[i],widths[i],heights[i]};
        };
        xess_vk_execute_params_t p{};
        p.colorTexture = input(0);
        p.depthTexture = input(1);
        p.velocityTexture = input(2);
        p.outputTexture = input(3);
        p.inputWidth = f.width;
        p.inputHeight = f.height;
        p.jitterOffsetX = f.jitterX;
        p.jitterOffsetY = f.jitterY;
        p.exposureScale = 1;
        p.resetHistory = f.reset;
        XESS(xessVKExecute(context,(VkCommandBuffer)f.command,&p));
        return 0;
    }
    ~XeSS() { if (context) xessDestroyContext(context); }
};

// The startup lock spans the query and the subsequent vkCreate* call.
template<class Info>
void addExtensions(Info& info, uint32_t count, const char* const* names) {
    static std::vector<const char*> merged;
    merged.clear();
    for (uint32_t j=0; j<info.enabledExtensionCount; ++j) merged.push_back(info.ppEnabledExtensionNames[j]);
    for (uint32_t j=0; j<count; ++j) {
        auto match = [&](const char* current) {return !std::strcmp(current,names[j]);};
        if (std::none_of(merged.begin(),merged.end(),match)) merged.push_back(names[j]);
    }
    info.enabledExtensionCount = uint32_t(merged.size());
    info.ppEnabledExtensionNames = merged.data();
}
}

EXPORT int trogon_xess_requirements(void* createInfo, uint64_t gpu, uint64_t instance) try {
    uint32_t count{};
    const char* const* extensions{};
    if (!instance) {
        auto& info = *static_cast<VkInstanceCreateInfo*>(createInfo);
        uint32_t version{};
        XESS(xessVKGetRequiredInstanceExtensions(&count,&extensions,&version));
        // The engine supplies writable VkApplicationInfo storage for this
        // call. Keep the shader target conservative even on a newer loader.
        auto* app = const_cast<VkApplicationInfo*>(info.pApplicationInfo);
        app->apiVersion = std::max(app->apiVersion,version);
        addExtensions(info,count,extensions);
    } else {
        auto& info = *static_cast<VkDeviceCreateInfo*>(createInfo);
        XESS(xessVKGetRequiredDeviceExtensions((VkInstance)instance,(VkPhysicalDevice)gpu,&count,&extensions));
        addExtensions(info,count,extensions);
        if (info.pEnabledFeatures || !info.pNext) return -1012;
        auto chain = const_cast<void*>(info.pNext);
        XESS(xessVKGetRequiredDeviceFeatures((VkInstance)instance,(VkPhysicalDevice)gpu,&chain));
        info.pNext = chain;
    }
    return 0;
} catch (...) { return -1006; }

EXPORT int trogon_xess(Frame* f, uint64_t size, uint64_t instance) try {
    return record<XeSS>(f,size,instance);
} catch (...) { return -1006; }

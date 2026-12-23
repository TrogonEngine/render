#include "vulkan.hpp"
#include <nvsdk_ngx_helpers_vk.h>
#include <filesystem>
#ifdef _WIN32
#include <windows.h>
#else
#include <dlfcn.h>
#endif

namespace {
#define NGX(call) do { auto r = (call); if (NVSDK_NGX_FAILED(r)) return int(r); } while (0)

// One NGX session per device, one feature and parameter map per view.
// Calls (including deletion) are serialized in record().
struct DLSS : Images {
    static inline VkDevice active{};
    static inline unsigned users{};
    NVSDK_NGX_Parameter* params{};
    NVSDK_NGX_Handle* feature{};
    bool acquired{};

    int init(const Frame& f, VkInstance instance) {
        if (users && active!=device) return -1003;
        if (!users) {
            // Restrict the additional NGX search path to this bridge's directory.
#ifdef _WIN32
            HMODULE module{};
            wchar_t file[32768]{};
            if (!GetModuleHandleExW(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS|GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                                    (LPCWSTR)&active,&module) || !GetModuleFileNameW(module,file,32768)) return -1004;
            auto dir = std::filesystem::path(file).parent_path().wstring();
#else
            Dl_info info{};
            if (!dladdr(&active,&info)) return -1004;
            auto dir = std::filesystem::path(info.dli_fname).parent_path().wstring();
#endif
            auto path = dir.c_str();
            NVSDK_NGX_FeatureCommonInfo common{};
            common.PathListInfo = {&path,1};
            NGX(NVSDK_NGX_VULKAN_Init_with_ProjectID(TROGON_PROJECT_ID,NVSDK_NGX_ENGINE_TYPE_CUSTOM,
                "Trogon",L".",instance,(VkPhysicalDevice)f.gpu,device,
                vkGetInstanceProcAddr,vkGetDeviceProcAddr,&common));
            active = device;
        }
        ++users;
        acquired = true;
        NGX(NVSDK_NGX_VULKAN_GetCapabilityParameters(&params));
        int available{};
        NGX(params->Get(NVSDK_NGX_Parameter_SuperSampling_Available,&available));
        if (!available) return -1005;
        NVSDK_NGX_DLSS_Create_Params p{};
        auto quality = f.width==f.outWidth ? NVSDK_NGX_PerfQuality_Value_DLAA :
                       (f.width*2<=f.outWidth ? NVSDK_NGX_PerfQuality_Value_MaxPerf : NVSDK_NGX_PerfQuality_Value_MaxQuality);
        p.Feature = {f.width,f.height,f.outWidth,f.outHeight,quality};
        p.InFeatureCreateFlags = NVSDK_NGX_DLSS_Feature_Flags_MVLowRes |
            NVSDK_NGX_DLSS_Feature_Flags_IsHDR | NVSDK_NGX_DLSS_Feature_Flags_AutoExposure;
        NGX(NGX_VULKAN_CREATE_DLSS_EXT1(device,(VkCommandBuffer)f.command,1,1,&feature,params,&p));
        return 0;
    }

    int execute(const Frame& f) {
        NVSDK_NGX_Resource_VK resources[4]{};
        for (int i=0;i<4;++i) {
            resources[i] = NVSDK_NGX_Create_ImageView_Resource_VK(views[i],images[i],range,formats[i],widths[i],heights[i],i==3);
        }
        NVSDK_NGX_VK_DLSS_Eval_Params p{};
        p.Feature.pInColor = &resources[0];
        p.pInDepth = &resources[1];
        p.pInMotionVectors = &resources[2];
        p.Feature.pInOutput = &resources[3];
        p.InRenderSubrectDimensions = {f.width,f.height};
        p.InMVScaleX = float(f.width);
        p.InMVScaleY = float(f.height);
        p.InJitterOffsetX = f.jitterX;
        p.InJitterOffsetY = f.jitterY;
        p.InReset = f.reset;
        p.InFrameTimeDeltaInMsec = f.elapsed;
        p.InPreExposure = 1;
        NGX(NGX_VULKAN_EVALUATE_DLSS_EXT((VkCommandBuffer)f.command,feature,params,&p));
        return 0;
    }

    ~DLSS() {
        if (feature) NVSDK_NGX_VULKAN_ReleaseFeature(feature);
        if (params) NVSDK_NGX_VULKAN_DestroyParameters(params);
        if (acquired && !--users) {
            NVSDK_NGX_VULKAN_Shutdown1(device);
            active = nullptr;
        }
    }
};
}
EXPORT int trogon_dlss(Frame* f, uint64_t size, uint64_t instance) try {
    return record<DLSS>(f,size,instance);
} catch (...) { return -1006; }

#pragma once
#include "frame.h"
#include <vulkan/vulkan.h>
#include <mutex>
#include <new>

struct Images {
    static constexpr VkImageSubresourceRange range{VK_IMAGE_ASPECT_COLOR_BIT,0,1,0,1};
    static constexpr VkFormat formats[]{VK_FORMAT_R16G16B16A16_SFLOAT, VK_FORMAT_R32_SFLOAT,
                                        VK_FORMAT_R16G16_SFLOAT, VK_FORMAT_R16G16B16A16_SFLOAT};
    VkDevice device{};
    VkImageView views[4]{};
    VkImage images[4]{};
    uint32_t widths[4]{}, heights[4]{};

    int create(const Frame& f) {
        device = (VkDevice)f.device;
        for (int i=0; i<4; ++i) {
            images[i] = (VkImage)f.images[i];
            widths[i] = i==3 ? f.outWidth : f.width;
            heights[i] = i==3 ? f.outHeight : f.height;
            VkImageViewCreateInfo ci{};
            ci.sType = VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO;
            ci.image = images[i];
            ci.viewType = VK_IMAGE_VIEW_TYPE_2D;
            ci.format = formats[i];
            ci.subresourceRange = range;
            if (auto status = vkCreateImageView(device,&ci,nullptr,&views[i])) return status;
        }
        return 0;
    }

    // The HAL lends GENERAL images. Both SDKs sample the inputs and
    // write the output as storage. Restore all layouts before returning.
    void inputs(VkCommandBuffer cmd, bool begin) const {
        VkImageMemoryBarrier barriers[3]{};
        for (int i=0; i<3; ++i) {
            auto& b = barriers[i];
            b.sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER;
            b.image = images[i];
            b.subresourceRange = range;
            b.srcQueueFamilyIndex = b.dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
            b.oldLayout = begin ? VK_IMAGE_LAYOUT_GENERAL : VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL;
            b.newLayout = begin ? VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL : VK_IMAGE_LAYOUT_GENERAL;
            b.srcAccessMask = begin ? VK_ACCESS_MEMORY_WRITE_BIT : VK_ACCESS_SHADER_READ_BIT;
            b.dstAccessMask = begin ? VK_ACCESS_SHADER_READ_BIT : VK_ACCESS_MEMORY_READ_BIT|VK_ACCESS_MEMORY_WRITE_BIT;
        }
        vkCmdPipelineBarrier(cmd,VK_PIPELINE_STAGE_ALL_COMMANDS_BIT,VK_PIPELINE_STAGE_ALL_COMMANDS_BIT,
                             0,0,nullptr,0,nullptr,3,barriers);
    }
    ~Images() {
        for (auto view : views) if (view) vkDestroyImageView(device,view,nullptr);
    }
};

template<class Context>
int record(Frame* f, uint64_t size, uint64_t instance) {
    if (!f || size!=sizeof(Frame) || !instance) return -1001;
    static std::mutex lock;
    std::lock_guard<std::mutex> guard(lock);
    auto* state = (Context*)f->state;
    if (!f->command) {
        delete state;
        f->state = 0;
        return 0;
    }
    if (!state) {
        state = new(std::nothrow) Context;
        if (!state) return -1002;
        f->state = (uint64_t)state;
        if (int err = state->create(*f)) return err;
        if (int err = state->init(*f,(VkInstance)instance)) return err;
    }
    state->inputs((VkCommandBuffer)f->command,true);
    int err = state->execute(*f);
    state->inputs((VkCommandBuffer)f->command,false);
    return err;
}

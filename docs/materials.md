# Surface layers and transparency

Use the same parameters on a runtime `gfx.MaterialParams` or the corresponding lower-case JSON fields in a baked material. The direct sun, point and spot shaders use the detailed lobes. Area lights retain their integrated LTC approximation.

- Wetness darkens diffuse colour and smooths the surface. Clearcoat adds a smooth dielectric layer. Sheen adds a grazing cloth lobe. Set each from 0 to 1.
- Anisotropy stretches the GGX highlight along the mesh tangent. Negative values exchange axes. The range is −1 to 1.
- Subsurface specifies RGB scattering distances in metres. The shader splits diffuse energy between the two sides using a normalized diffusion profile over the slab thickness. An omitted thickness uses 1 mm for this term. The approximation is local to a fragment.
- Use alpha blend, `glass_ior` between 1 and 3, a positive thickness in metres and RGB absorption per metre for glass or a water surface. For water try 1.333. Refraction samples the opaque HDR snapshot. Nearer obstructions, offscreen rays and zero thickness use environment radiance. Transparent objects cannot refract one another. Ray shadows attenuate by opacity. Raster shadow maps exclude blended materials.

Enable **Order-independent transparency** in Studio's GPU pipeline settings or set `Config.OrderIndependentTransparency`. The single-sample RGBA16F accumulator costs eight bytes per allocated pixel. It adds optical depths and combines radiance as a homogeneous mixture, retaining the product of the layers' transmittances. Strongly separated opaque-looking layers can lose depth ordering. Additive lights draw after the mixture. Explicit billboard layers or custom material shaders select the ordered pass for the view. Defocus uses opaque depth.

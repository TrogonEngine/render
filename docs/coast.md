# Water and weather

Advance a WeatherCycle on simulation ticks with the active Forecast. Apply
to a fresh packet once after setting the primary camera. The sun, sky
radiance, exposure, clouds, fog, wind and GPU precipitation use this one
forecast. Enable DynamicGI when creating the renderer to propagate sky
and sun changes through its probe budget. Preserve the cycle's wetness,
puddles and snow with a simulation checkpoint for replay. The built-in
opaque PBR shader distributes coverage by surface orientation and world
position. There is no per-texel runoff or indoor precipitation mask.

Create one Ocean. Supply terrain height in OceanFrame.Bed and trace a
channel from upstream to the sea using WaterNode widths and levels. Widen
a constant-level section to form a lake. The mouth must equal Center.Y.
Channel and Wake positions are packet XZ. Sample Surface for buoyancy and
supply up to 32 object wakes per update. A stationary wake is an expanding
ring. Surface excludes wind swell. Call Immerse with the primary eye after
weather and before Append to blend absorption and caustics at the waterline.
Immersion is shared by views of that packet. Render cameras in different
media in separate packets. The procedural caustics use opaque scene depth.

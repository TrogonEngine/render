fn beam_gain(profile:u32, pattern:u32, beam:vec3<f32>, axis:vec3<f32>, outer:f32)->f32 {
    if (profile|pattern)==0u {return 1.0;}
    let c=dot(beam,axis);
    if pattern!=0u {
        if c<=0.0 {return 0.0;}
        let up=select(vec3<f32>(0,1,0),vec3<f32>(0,0,1),abs(axis.y)>0.99);
        let right=normalize(cross(axis,up));
        let scale=2.0*outer/(max(c,1e-5)*sqrt(max(1e-6,1.0-outer*outer)));
        let cell=vec2<u32>(clamp(vec2<f32>(2.0)+scale*vec2<f32>(dot(beam,right),-dot(beam,cross(right,axis))),vec2<f32>(0.0),vec2<f32>(3.0)));
        if (pattern & (1u<<(4u*cell.y+cell.x)))==0u {return 0.0;}
    }
    if profile==0u {return 1.0;}
    let t=clamp(3.0*(1.0-c)/max(1e-5,1.0-outer),0.0,3.0);
    let k=min(2u,u32(t));
    let samples=profile>>(4u*k);
    return mix(f32(samples&15u),f32((samples>>4u)&15u),t-f32(k))/15.0;
}

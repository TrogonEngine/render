// Layout from neuraltexture.Compress. Header 5 words, eight weight rows
// of 16 packed RGBA values each, then 4 words per 4x4 latent block.

// Return the start word, columns, width and height of one resident mip.
fn neural_level(level:u32) -> vec4<u32> {
    var size=vec2<u32>(encoded[1],encoded[2]);
    var base=133u;
    for(var j=0u;j<level;j++){
        let blocks=(size+3u)/4u;
        base+=blocks.x*blocks.y*4u;
        size=max(size/2u,vec2<u32>(1u));
    }
    return vec4<u32>(base,(size.x+3u)/4u,size);
}

fn bytes4(word:u32) -> vec4<i32> {
    return vec4<i32>((vec4<u32>(word)>>vec4<u32>(0u,8u,16u,24u)) & vec4<u32>(255u));
}

fn signed4(word:u32) -> vec4<i32> {
    return bytes4(word^0x80808080u)-vec4<i32>(128);
}

fn neural_texel(offset:u32, columns:u32, p:vec2<u32>) -> vec4<f32> {
    let at=offset+4u*(p.y/4u*columns+p.x/4u);
    let pixel=5u+(p.y%4u)*4u+p.x%4u;
    let center=bytes4(encoded[at]);
    let scale=bytes4(encoded[at+1u]);
    var sum=vec4<i32>(0);
    for(var k=0u;k<2u;k++){
        let z=signed4(encoded[at+2u+k]);
        let row=pixel+64u*k;
        sum+=signed4(encoded[row])*z.x+signed4(encoded[row+16u])*z.y
            +signed4(encoded[row+32u])*z.z+signed4(encoded[row+48u])*z.w;
    }
    // Match CPU nearest-byte rounding with the two int8 denominators.
    let v=clamp((center*16129+scale*4*sum+vec4<i32>(8064))/16129,vec4<i32>(0),vec4<i32>(255));
    let rgba=vec4<f32>(v)/255.0;
    if (encoded[4]&0x0000ff00u)==0u {return rgba;}
    // Convert sRGB before filtering or writing to an sRGB attachment.
    let c=rgba.rgb;
    let linear=select(pow((c+0.055)/1.055,vec3<f32>(2.4)),c/12.92,c<=vec3<f32>(0.04045));
    return vec4<f32>(linear,rgba.a);
}

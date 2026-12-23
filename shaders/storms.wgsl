// Same radial profile as Forecast.At. Keep packet coordinates independent
// of the moving noise domain of the cloud bank.
fn storm_at(p:vec2<f32>) -> vec3<f32> {
    var result = vec3<f32>(0.0);
    for(var i=0u;i<4u;i++){
        let cell = frame.storms[i];
        if cell.z<=0.0 {break;}
        let w = 1.0-smoothstep(0.25,1.0,length(p-cell.xy)*cell.z);
        result = max(result,vec3<f32>(cell.w,frame.precipitation[i].xy)*w);
    }
    return result;
}

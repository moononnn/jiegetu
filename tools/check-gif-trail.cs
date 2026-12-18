// Offline check against a built wgc-record.exe. Never construct CursorPainter or open a capture source.
using System;
using System.Collections;
using System.IO;
using System.Reflection;
using System.Runtime.Serialization;

static class CheckGifTrail {
    const BindingFlags Private = BindingFlags.Instance | BindingFlags.NonPublic;
    const int W=640, H=480, R=120;

    static double Check(Type type, bool overlay, bool mixed) {
        object painter = FormatterServices.GetUninitializedObject(type);
        var samplesField = type.GetField("trail", Private);
        var samples = (IList)Activator.CreateInstance(samplesField.FieldType);
        samplesField.SetValue(painter, samples);
        var touched = type.GetField("touched", Private);
        touched.SetValue(painter, Activator.CreateInstance(touched.FieldType));
        type.GetField("trailLock", Private).SetValue(painter, new object());
        var sample = type.GetNestedType("Sample", BindingFlags.NonPublic);
        // Worker at 8 ms, main capture at 100 ms. Only the worker is scaled in the faulty case.
        for (int ms=0; ms<=960; ms+=4) {
            if (ms%8!=0 && ms%100!=0) continue;
            double scale = mixed && ms%100!=0 ? 0.5 : 1;
            double angle = ms / 300.0;
            object p = Activator.CreateInstance(sample);
            sample.GetField("X").SetValue(p, (W/2+R*Math.Cos(angle))*scale);
            sample.GetField("Y").SetValue(p, (H/2+R*Math.Sin(angle))*scale);
            sample.GetField("T").SetValue(p, (double)ms);
            sample.GetField("Kind").SetValue(p, -1);
            samples.Add(p);
        }
        byte[] pixels = new byte[W*H*4];
        type.GetMethod(overlay ? "DrawTrailLayer" : "DrawTrail", Private).Invoke(painter, new object[]{pixels,W,H,0,0,960.0});
        int total=0, near=0;
        for(int y=0; y<H; y++) for(int x=0; x<W; x++) {
            int i=4*(y*W+x);
            if ((pixels[i]|pixels[i+1]|pixels[i+2])==0) continue;
            total++;
            double dx=x+.5-W/2, dy=y+.5-H/2;
            if (Math.Abs(Math.Sqrt(dx*dx+dy*dy)-R)<=6) near++;
        }
        Console.WriteLine("{0} {1}: {2}/{3} pixels near path",overlay?"overlay":"frame", mixed?"mixed":"physical", near,total);
        if (total==0) throw new Exception("missing trail");
        return (double)near/total;
    }
    static int Main(string[] args) {
        var type=Assembly.LoadFrom(Path.GetFullPath(args[0])).GetType("CursorPainter",true);
        foreach(bool layer in new bool[]{false,true}) {
            if (Check(type,layer,true)>=0.8 || Check(type,layer,false)<0.98) return 1;
        }
        return 0;
    }
}

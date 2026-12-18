// Windows Graphics Capture, cursor excluded at the capture source.
// No input injection, cursor hiding, pixel repair, files or network.
// args: x y width height            one long-image sample, up to 16,000,000 pixels
// args: x y width height --record   GIF: pointer and effects, up to 4M pixels
// args: x y width height --video    video: pointer only; recorder page composites the effects
// args: x y width height --snapshot one plain full-screen snapshot, up to 36,000,000 pixels
// args: x y width height --snapshot-lazy same snapshot budget, but defer frame pool/session/staging/pixels
//        and StartCapture until the first N command; monitor/D3D device/item are prepared upfront.
//        Older helpers reject this unknown fifth flag before any capture starts.
// args: --monitor-info x y width height  read-only monitor rectangle query; exits before WGC/D3D/pixels
// args: --workarea-info x y width height  read-only work-area rectangle query for the same monitor; no pixels
// args: --fit-selection-window HWND ownerPID nonce x y width height  fit our own hidden window to a monitor; no pixels
// args: --fit-hidden-window HWND ownerPID nonce x y width height  fit our own hidden sub-rect (bar) inside one monitor
// args: --fit-desktop-window HWND ownerPID nonce x y width height  fit our own hidden window to the whole desktop union
// args: --check-desktop-window HWND ownerPID nonce x y width height  read-only: that hidden window still equals the union
// stdin: N=request ROI snapshot, Q/EOF=exit. stdout: JGC2 + uint32 width,height,sequence,flags.
// flags=1: one fresh WGC frame followed by RGBA; flags=0: no new frame, header only.
using System;
using System.Collections.Generic;
using System.IO;
using System.Diagnostics;
using System.Text;
using System.Runtime.InteropServices;
using System.Runtime.InteropServices.WindowsRuntime;
using System.Threading;
using System.Windows.Automation;
// 只给按键标签画字用，别名避开本文件自己的 Point 与 Windows.Graphics 里的同名类型。
using Drawing = System.Drawing;
using Drawing2D = System.Drawing.Drawing2D;
using DrawingImaging = System.Drawing.Imaging;
using DrawingText = System.Drawing.Text;
using Windows.Graphics.Capture;
using Windows.Graphics.DirectX;
using Windows.Graphics.DirectX.Direct3D11;

// Screen rectangle shared by the capture path and the window-region helpers.
// Kept at namespace level so the pure geometry helpers never depend on the capture class.
[StructLayout(LayoutKind.Sequential)] struct Rect { public int Left, Top, Right, Bottom; }
[StructLayout(LayoutKind.Sequential)] struct Point { public int X, Y; }

class WgcCapture {
    [StructLayout(LayoutKind.Sequential)] struct MonitorInfo { public int Size; public Rect Monitor, Work; public uint Flags; }
    [StructLayout(LayoutKind.Sequential, CharSet=CharSet.Unicode)] struct OutputDesc {
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst=32)] public string Name;
        public Rect Desktop; public int Attached; public uint Rotation; public IntPtr Monitor;
    }
    [StructLayout(LayoutKind.Sequential)] struct TextureDesc {
        public uint Width, Height, MipLevels, ArraySize, Format, SampleCount, SampleQuality, Usage, BindFlags, CPUAccessFlags, MiscFlags;
    }
    [StructLayout(LayoutKind.Sequential)] struct Box { public uint Left, Top, Front, Right, Bottom, Back; }
    [StructLayout(LayoutKind.Sequential)] struct Mapped { public IntPtr Data; public uint RowPitch, DepthPitch; }
    [ComImport, Guid("3628e81b-3cac-4c60-b7f4-23ce0e0c3356"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface CaptureInterop {
        void CreateForWindow(IntPtr window, ref Guid iid, out IntPtr item);
        void CreateForMonitor(IntPtr monitor, ref Guid iid, out IntPtr item);
    }
    [ComImport, Guid("a9b3d012-3df2-4ee3-b8d1-8695f457d3c1"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface SurfaceInterop { void GetInterface(ref Guid iid, out IntPtr result); }
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate int EnumAt(IntPtr self, uint index, out IntPtr item);
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate int GetOutputDesc(IntPtr self, out OutputDesc desc);
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate int CreateTexture(IntPtr self, ref TextureDesc desc, IntPtr data, out IntPtr texture);
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate void CopyRegion(IntPtr self, IntPtr target, uint targetSubresource, uint x, uint y, uint z, IntPtr source, uint sourceSubresource, ref Box box);
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate int MapTexture(IntPtr self, IntPtr texture, uint subresource, uint type, uint flags, out Mapped mapped);
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate void UnmapTexture(IntPtr self, IntPtr texture, uint subresource);
    [UnmanagedFunctionPointer(CallingConvention.StdCall)] delegate int DeviceStatus(IntPtr self);
    delegate bool MonitorEnum(IntPtr monitor, IntPtr hdc, IntPtr rect, IntPtr data);
    [DllImport("kernel32.dll")] static extern uint GetCurrentThreadId();
    [DllImport("user32.dll")] static extern IntPtr GetThreadDesktop(uint thread);
    [DllImport("user32.dll")] static extern IntPtr OpenInputDesktop(uint flags, bool inherit, uint access);
    [DllImport("user32.dll")] static extern bool CloseDesktop(IntPtr desktop);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern bool GetUserObjectInformation(IntPtr obj, int index, StringBuilder value, uint length, out uint needed);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")] static extern IntPtr MonitorFromRect(ref Rect rect, uint flags);
    [DllImport("user32.dll")] static extern bool EnumDisplayMonitors(IntPtr hdc, IntPtr clip, MonitorEnum callback, IntPtr data);
    [DllImport("user32.dll")] static extern bool GetMonitorInfo(IntPtr monitor, ref MonitorInfo info);
    [DllImport("user32.dll")] static extern IntPtr MonitorFromWindow(IntPtr window, uint flags);
    [DllImport("user32.dll")] static extern bool IsWindow(IntPtr window);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr window);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr window, out uint pid);
    [DllImport("user32.dll")] static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr window, out Rect rect);
    [DllImport("user32.dll")] static extern IntPtr GetTopWindow(IntPtr window);
    [DllImport("user32.dll")] static extern IntPtr GetWindow(IntPtr window, uint command);
    [DllImport("user32.dll")] static extern bool IsIconic(IntPtr window);
    [DllImport("user32.dll")] static extern bool GetClientRect(IntPtr window, out Rect rect);
    [DllImport("user32.dll")] static extern bool ClientToScreen(IntPtr window, ref Point point);
    [DllImport("user32.dll")] static extern bool EnumChildWindows(IntPtr parent, EnumChildProc callback, IntPtr data);
    [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr window, uint flags);
    delegate bool EnumChildProc(IntPtr child, IntPtr data);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetClassName(IntPtr window, StringBuilder text, int count);
    [DllImport("dwmapi.dll", EntryPoint="DwmGetWindowAttribute")] static extern int DwmRect(IntPtr window, int attribute, out Rect rect, int size);
    [DllImport("dwmapi.dll", EntryPoint="DwmGetWindowAttribute")] static extern int DwmInt(IntPtr window, int attribute, out int value, int size);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr window, StringBuilder text, int maxCount);
    [DllImport("dxgi.dll")] static extern int CreateDXGIFactory1(ref Guid iid, out IntPtr factory);
    [DllImport("d3d11.dll")] static extern int D3D11CreateDevice(IntPtr adapter, uint driverType, IntPtr software, uint flags, IntPtr featureLevels, uint count, uint sdkVersion, out IntPtr device, out uint featureLevel, out IntPtr context);
    [DllImport("d3d11.dll")] static extern int CreateDirect3D11DeviceFromDXGIDevice(IntPtr device, out IntPtr result);
    static T Method<T>(IntPtr instance, int slot) where T : class {
        return (T)(object)Marshal.GetDelegateForFunctionPointer(Marshal.ReadIntPtr(Marshal.ReadIntPtr(instance), slot * IntPtr.Size), typeof(T));
    }
    static string DesktopName(IntPtr desktop) {
        var name=new StringBuilder(256); uint needed;
        if (desktop==IntPtr.Zero || !GetUserObjectInformation(desktop,2,name,512,out needed)) throw new Exception("input-desktop-unavailable");
        return name.ToString();
    }
    static void CheckInputDesktop(string expected) {
        IntPtr desktop=OpenInputDesktop(0,false,1);
        try { if (!String.Equals(DesktopName(desktop),expected,StringComparison.Ordinal)) throw new Exception("input-desktop-changed"); }
        finally { if (desktop!=IntPtr.Zero) CloseDesktop(desktop); }
    }
    static bool Same(Rect a, Rect b) { return a.Left==b.Left && a.Top==b.Top && a.Right==b.Right && a.Bottom==b.Bottom; }
    // Session flags shared by the eager and lazy setup paths; cursor/border behaviour must stay identical.
    static void ConfigureSession(GraphicsCaptureSession session, bool recording) {
#if INCLUDE_CURSOR_TEST
        // Separate test executable only: proves that the same capture source can see the real pointer.
        session.IsCursorCaptureEnabled=true;
        if (!session.IsCursorCaptureEnabled) throw new Exception("test-cursor-unavailable");
#else
        // The pointer is never taken from the capture session, recording included: on this machine
        // leaving it on puts a second, lagging cursor on screen and inside every recorded frame.
        // Recording paints its own pointer from GetCursorInfo instead (see CursorPainter below).
        session.IsCursorCaptureEnabled=false;
        if (session.IsCursorCaptureEnabled) throw new Exception("cursor-exclusion-unavailable");
#endif
        // No permission prompts or global OS changes. A system capture border may remain if borderless access is unavailable.
        try { session.IsBorderRequired=false; } catch (Exception) { }
    }
    static void Release(ref IntPtr value) { if (value != IntPtr.Zero) { Marshal.Release(value); value=IntPtr.Zero; } }
    static IntPtr AdapterFor(IntPtr monitor) {
        IntPtr factory=IntPtr.Zero, adapter=IntPtr.Zero, output=IntPtr.Zero;
        try {
            var iid=new Guid("770aae78-f26f-4dba-a829-253c83d1b387");
            Marshal.ThrowExceptionForHR(CreateDXGIFactory1(ref iid, out factory));
            var adapters=Method<EnumAt>(factory, 12); // IDXGIFactory1::EnumAdapters1
            for (uint a=0; a<32; a++) {
                int hr=adapters(factory, a, out adapter);
                if (hr==unchecked((int)0x887A0002)) break;
                Marshal.ThrowExceptionForHR(hr);
                var outputs=Method<EnumAt>(adapter, 7); // IDXGIAdapter::EnumOutputs
                for (uint o=0; o<64; o++) {
                    hr=outputs(adapter, o, out output);
                    if (hr==unchecked((int)0x887A0002)) break;
                    Marshal.ThrowExceptionForHR(hr);
                    OutputDesc desc; Marshal.ThrowExceptionForHR(Method<GetOutputDesc>(output, 7)(output, out desc));
                    Release(ref output);
                    if (desc.Monitor==monitor) { IntPtr found=adapter; adapter=IntPtr.Zero; return found; }
                }
                Release(ref adapter);
            }
            throw new Exception("monitor-adapter-not-found");
        } finally { Release(ref output); Release(ref adapter); Release(ref factory); }
    }
    // Union of every real monitor rectangle. Monitors are enumerated under PMv2 so the values are physical
    // pixels, and a layout with a hole keeps that hole inside the union (the hole is the canvas, not a monitor).
    static Rect DesktopUnion() {
        var monitors=new List<Rect>();
        bool enumerated=EnumDisplayMonitors(IntPtr.Zero,IntPtr.Zero,delegate(IntPtr monitor,IntPtr hdc,IntPtr rect,IntPtr data) {
            var info=new MonitorInfo {Size=Marshal.SizeOf(typeof(MonitorInfo))};
            if (!GetMonitorInfo(monitor,ref info)) return false;
            monitors.Add(info.Monitor); return true;
        },IntPtr.Zero);
        if (!enumerated || monitors.Count==0) throw new Exception("monitor-enumeration-failed");
        int left=Int32.MaxValue, top=Int32.MaxValue, right=Int32.MinValue, bottom=Int32.MinValue;
        foreach (var monitor in monitors) {
            if (monitor.Left<left) left=monitor.Left;
            if (monitor.Top<top) top=monitor.Top;
            if (monitor.Right>right) right=monitor.Right;
            if (monitor.Bottom>bottom) bottom=monitor.Bottom;
        }
        if (right<=left || bottom<=top) throw new Exception("desktop-union-empty");
        return new Rect {Left=left,Top=top,Right=right,Bottom=bottom};
    }
    // Metadata only: the hint rectangle picks the monitor, nothing is captured or allocated.
    static void WriteMonitorInfo(Stream output, Rect monitor) {
        byte[] json=Encoding.UTF8.GetBytes("{\"x\":"+monitor.Left+",\"y\":"+monitor.Top+",\"width\":"+(monitor.Right-monitor.Left)+",\"height\":"+(monitor.Bottom-monitor.Top)+"}");
        output.Write(json,0,json.Length); output.Flush();
    }
    static void Write(Stream output, int width, int height, uint sequence, bool fresh, byte[] bytes) {
        byte[] header=new byte[20]; header[0]=74; header[1]=71; header[2]=67; header[3]=50;
        Buffer.BlockCopy(BitConverter.GetBytes(width),0,header,4,4); Buffer.BlockCopy(BitConverter.GetBytes(height),0,header,8,4);
        Buffer.BlockCopy(BitConverter.GetBytes(sequence),0,header,12,4); Buffer.BlockCopy(BitConverter.GetBytes(fresh ? 1U : 0U),0,header,16,4);
        output.Write(header,0,20); if (fresh) output.Write(bytes,0,bytes.Length); output.Flush();
    }
    // 视频帧改发 JPEG：原像素一帧 12MB，过 WebView2 那一程只有 ~100MB/s，页面每秒只拿到 5~6 张。
    // 在本进程里用系统自带的 GDI+ 编成 JPEG（约 20ms、几百 KB），页面再用 createImageBitmap 解回画布。
    // 协议：flags=0 无新帧、不带负载；flags=2 表示后面跟 uint32 长度 + JPEG 字节。
    static void WriteVideo(Stream output, int width, int height, uint sequence, bool fresh, byte[] rgba) {
        byte[] jpeg=fresh ? EncodeJpeg(rgba,width,height) : null;
        byte[] header=new byte[20]; header[0]=74; header[1]=71; header[2]=67; header[3]=50;
        Buffer.BlockCopy(BitConverter.GetBytes(width),0,header,4,4); Buffer.BlockCopy(BitConverter.GetBytes(height),0,header,8,4);
        Buffer.BlockCopy(BitConverter.GetBytes(sequence),0,header,12,4); Buffer.BlockCopy(BitConverter.GetBytes(jpeg!=null ? 2U : 0U),0,header,16,4);
        output.Write(header,0,20);
        if (jpeg!=null) {
            byte[] length=BitConverter.GetBytes(jpeg.Length);
            output.Write(length,0,4); output.Write(jpeg,0,jpeg.Length);
        }
        output.Flush();
    }
    const int VideoJpegQuality=88;
    static byte[] jpegScratch=null; static DrawingImaging.ImageCodecInfo jpegCodec=null; static DrawingImaging.EncoderParameters jpegParams=null;
    static byte[] EncodeJpeg(byte[] rgba, int width, int height) {
        int total=checked(width*height*4);
        if (jpegScratch==null || jpegScratch.Length!=total) jpegScratch=new byte[total];
        // GDI+ 的 32bpp 内存顺序是 BGRA，把 helper 里的 RGBA 换过去。
        for (int i=0;i<total;i+=4) { jpegScratch[i]=rgba[i+2]; jpegScratch[i+1]=rgba[i+1]; jpegScratch[i+2]=rgba[i]; jpegScratch[i+3]=255; }
        if (jpegCodec==null) {
            foreach (var candidate in DrawingImaging.ImageCodecInfo.GetImageEncoders()) if (candidate.MimeType=="image/jpeg") jpegCodec=candidate;
            if (jpegCodec==null) throw new Exception("jpeg-encoder-missing");
        }
        if (jpegParams==null) { jpegParams=new DrawingImaging.EncoderParameters(1); jpegParams.Param[0]=new DrawingImaging.EncoderParameter(DrawingImaging.Encoder.Quality,(long)VideoJpegQuality); }
        using (var bmp=new Drawing.Bitmap(
            width,height,DrawingImaging.PixelFormat.Format32bppArgb)) {
            var data=bmp.LockBits(new Drawing.Rectangle(0,0,width,height),DrawingImaging.ImageLockMode.WriteOnly,DrawingImaging.PixelFormat.Format32bppArgb);
            try { for (int y=0;y<height;y++) Marshal.Copy(jpegScratch,checked(y*width*4),IntPtr.Add(data.Scan0,y*data.Stride),width*4); }
            finally { bmp.UnlockBits(data); }
            using (var ms=new MemoryStream(Math.Max(65536,total/8))) { bmp.Save(ms,jpegCodec,jpegParams); return ms.ToArray(); }
        }
    }
    static bool ValidWindowRect(Rect r) {
        return Math.Abs((long)r.Left)<=1000000 && Math.Abs((long)r.Top)<=1000000 &&
            (long)r.Right-r.Left>0 && (long)r.Bottom-r.Top>0 && (long)r.Right-r.Left<=4000000 && (long)r.Bottom-r.Top<=4000000;
    }
    static void WriteWindowRegions(Stream output, uint ownPid) {
        var collection=CollectWindowRegions(ownPid,null,false);
        WindowRegionGeometry.ApplyGlobalCap(collection.Rows);
        string json=WindowRegionGeometry.SerializeSnapshot(collection.Rows);
        byte[] bytes=Encoding.UTF8.GetBytes(json);
        output.Write(bytes,0,bytes.Length); output.Flush();
    }
    // One base pass preserves top-level Z order and child-HWND fallback. UIA is only run by the
    // opt-in counter report; production detail is a separate, later MSAA query by opaque root keys.
    class WindowRegionCollection {
        public List<WindowRegionGeometry.Row> Rows=new List<WindowRegionGeometry.Row>();
        public List<IntPtr> Handles=new List<IntPtr>();
        public List<int> ChildValid=new List<int>();
        public List<KeyValuePair<int, IRegionSource>> Sources=new List<KeyValuePair<int, IRegionSource>>();
        public long ElapsedMs;
    }
    static WindowRegionCollection CollectWindowRegions(uint ownPid, List<int> probeOrdinals, bool includeUia) {
        var startedAt=DateTime.UtcNow;
        var collection=new WindowRegionCollection();
        if (SetThreadDpiAwarenessContext(new IntPtr(-4))==IntPtr.Zero) throw new Exception("dpi-context-failed");
        // Capture the foreground identity before the selection window can be shown. An own/hidden
        // foreground row is blocked and therefore never becomes a detail target.
        IntPtr foreground=GetForegroundWindow();
        IntPtr foregroundRoot=foreground==IntPtr.Zero?IntPtr.Zero:GetAncestor(foreground,2);
        var seen=new HashSet<IntPtr>();
        // Explicit top-to-bottom Z order, bounded even if windows disappear or handles are recycled.
        IntPtr window=GetTopWindow(IntPtr.Zero);
        for (int visited=0; window!=IntPtr.Zero && visited<4096 && collection.Rows.Count<WindowRegionGeometry.MaxRows; visited++) {
            if (!seen.Add(window)) break;
            IntPtr next=GetWindow(window,2);
            uint pid, threadId; int cloaked; Rect bounds;
            var name=new StringBuilder(256);
            if (IsWindow(window) && IsWindowVisible(window) && !IsIconic(window) &&
                (threadId=GetWindowThreadProcessId(window,out pid))!=0 &&
                DwmInt(window,14,out cloaked,4)==0 && cloaked==0 && GetClassName(window,name,name.Capacity)>0 &&
                name.ToString()!="Progman" && name.ToString()!="WorkerW") {
                if (DwmRect(window,9,out bounds,Marshal.SizeOf(typeof(Rect)))!=0) {
                    if (!GetWindowRect(window,out bounds)) { window=next; continue; }
                }
                if (ValidWindowRect(bounds)) {
                    var row=new WindowRegionGeometry.Row(); row.Bounds=bounds;
                    if (pid==ownPid) {
                        // Our own top-level windows keep their Z position (they occlude what is behind them)
                        // but are never selectable, so no client rectangle and no element regions are queried.
                        row.Blocked=true;
                    } else {
                        Rect client;
                        if (GetClientRect(window,out client)) {
                            var a=new Point {X=client.Left,Y=client.Top}; var b=new Point {X=client.Right,Y=client.Bottom};
                            if (ClientToScreen(window,ref a) && ClientToScreen(window,ref b)) {
                                var c=new Rect {Left=Math.Max(bounds.Left,a.X),Top=Math.Max(bounds.Top,a.Y),Right=Math.Min(bounds.Right,b.X),Bottom=Math.Min(bounds.Bottom,b.Y)};
                                if (ValidWindowRect(c)) { row.HasClient=true; row.Client=c; }
                            }
                        }
                        row.NativeKey=WindowRegionGeometry.MakeNativeKey(pid,threadId,window);
                    }
                    collection.Rows.Add(row); collection.Handles.Add(window);
                    collection.ChildValid.Add(0);
                }
            }
            window=next;
        }
        // Visible child HWND rectangles, bounded by a global visit and region budget.
        var scan=new ChildScan();
        for (int i=0;i<collection.Rows.Count && scan.Visits<ChildScan.MaxVisits && scan.Collected<ChildScan.MaxRegions;i++) {
            if (collection.Rows[i].Blocked) continue;
            var container=collection.Rows[i].HasClient?collection.Rows[i].Client:collection.Rows[i].Bounds;
            var raw=new List<Rect>();
            int before=scan.Collected;
            CollectChildRegions(collection.Handles[i],container,scan,raw);
            collection.ChildValid[i]=scan.Collected-before;
            var normalized=new List<Rect>();
            foreach (var rect in raw) { Rect ok; if (WindowRegionGeometry.TryNormalize(rect,container,out ok)) normalized.Add(ok); }
            WindowRegionGeometry.Merge(normalized,container,collection.Rows[i].Regions);
        }
        // Select at most two unblocked, client-bearing roots. Foreground wins, then client area;
        // the flag is private metadata for the later MSAA process and does not change the row order.
        int foregroundIndex=-1;
        if (foregroundRoot!=IntPtr.Zero) {
            for (int i=0;i<collection.Rows.Count;i++) if (collection.Handles[i]==foregroundRoot) { foregroundIndex=i; break; }
        }
        foreach (var index in WindowRegionPublisher.SelectProbeRoots(collection.Rows,foregroundIndex,probeOrdinals)) {
            if (index<0 || index>=collection.Rows.Count || collection.Handles[index]==IntPtr.Zero) continue;
            collection.Rows[index].DetailRoot=true;
            if (includeUia) {
                try { collection.Sources.Add(new KeyValuePair<int, IRegionSource>(index,UiaRegionProbe.Create(collection.Handles[index]))); }
                catch { /* the explicit diagnostic report records a missing probe */ }
            }
        }
        collection.ElapsedMs=(long)(DateTime.UtcNow-startedAt).TotalMilliseconds;
        return collection;
    }
    // Diagnostic report: counters, stages and error identity only. No coordinate, handle, pid,
    // title, class name, text or pixel ever reaches this output.
    static void WriteWindowRegionsReport(Stream output, uint ownPid, List<int> probeOrdinals) {
        var startedAt=DateTime.UtcNow;
        var collection=CollectWindowRegions(ownPid,probeOrdinals,true);
        WindowRegionPublisher.Publish(collection.Rows,collection.Sources,WindowRegionPublisher.BudgetMs);
        var roots=new List<WindowRegionRootView>();
        for (int i=0;i<collection.Rows.Count;i++) {
            var view=new WindowRegionRootView {Ordinal=i,Blocked=collection.Rows[i].Blocked,HasClient=collection.Rows[i].HasClient,
                ChildValid=collection.ChildValid[i],Uia=new RegionStatsView {Stage="not-probed"}};
            foreach (var pair in collection.Sources) if (pair.Key==i) view.Uia=pair.Value.Stats.View();
            roots.Add(view);
        }
        string json=WindowRegionReport.Build(roots,collection.Sources.Count,collection.ElapsedMs,
            (long)(DateTime.UtcNow-startedAt).TotalMilliseconds);
        byte[] bytes=Encoding.UTF8.GetBytes(json);
        output.Write(bytes,0,bytes.Length); output.Flush();
    }
    // Bounded child HWND scan: one global visit budget and one global valid-region budget.
    class ChildScan {
        public const int MaxVisits=1024;
        public const int MaxRegions=128;
        public int Visits;
        public int Collected;
    }
    static void CollectChildRegions(IntPtr parent, Rect container, ChildScan scan, List<Rect> output) {
        EnumChildProc callback = delegate(IntPtr child, IntPtr data) {
            var state = (ChildScan)GCHandle.FromIntPtr(data).Target;
            state.Visits++;
            if (state.Visits>ChildScan.MaxVisits || state.Collected>=ChildScan.MaxRegions) return false;
            Rect rect;
            if (IsWindow(child) && IsWindowVisible(child) && !IsIconic(child) && GetWindowRect(child,out rect) && ValidWindowRect(rect)) {
                state.Collected++; output.Add(rect);
            }
            return true;
        };
        var handle = GCHandle.Alloc(scan);
        try { EnumChildWindows(parent, callback, GCHandle.ToIntPtr(handle)); }
        catch { /* a failed child scan only costs regions */ }
        finally { handle.Free(); GC.KeepAlive(callback); }
    }
    // Count-only diagnostic on the production path: the same base collection and the same MSAA
    // probe as the live query, but only stage/status tokens and counters are printed.
    // With explicit target arguments it probes exactly those roots; without them it selects the
    // roots with the production rule and probes those.
    public static void WriteMsaaReport(Stream output,uint ownPid,string[] args) {
        if (args.Length==2) {
            var collection=CollectWindowRegions(ownPid,null,false);
            // The same roots the live snapshot marked as detail roots: no second selection rule.
            var targets=new List<MsaaWindowRegionQuery.Target>();
            foreach (var row in collection.Rows) {
                if (!row.DetailRoot || String.IsNullOrEmpty(row.NativeKey)) continue;
                MsaaWindowRegionQuery.Target target;
                if (!MsaaWindowRegionQuery.TryBuildTarget(row.NativeKey,row.Bounds,row.HasClient?row.Client:row.Bounds,out target)) continue;
                targets.Add(target);
            }
            MsaaWindowRegionQuery.WriteReport(output,targets,collection.Rows.Count,targets.Count);
            return;
        }
        var parsed=MsaaWindowRegionQuery.ParseTargets(ownPid,args,"--window-regions-msaa-report",MsaaWindowRegionQuery.ReportMaxRoots);
        MsaaWindowRegionQuery.WriteReport(output,parsed,0,parsed.Count);
    }
    // Experimental only (not wired into the live query): probe one base row with the geometry-only
    // UIA path under a fixed budget and report counts only.
    public static void WriteUiaPanelProbe(Stream output,uint ownPid,string[] args) {
        if (args==null || args.Length<3 || args.Length>4) throw new Exception("invalid-arguments");
        int ordinal,budgetMs=2000;
        if (!int.TryParse(args[2],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out ordinal) || ordinal<0) throw new Exception("invalid-arguments");
        if (args.Length==4 && (!int.TryParse(args[3],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out budgetMs) || budgetMs<100 || budgetMs>20000)) throw new Exception("invalid-arguments");
        var collection=CollectWindowRegions(ownPid,null,false);
        if (ordinal>=collection.Rows.Count) throw new Exception("invalid-arguments");
        var row=collection.Rows[ordinal];
        if (row.Blocked || collection.Handles[ordinal]==IntPtr.Zero) throw new Exception("invalid-arguments");
        long elapsed;
        string json=UiaPanelProbe.Build(collection.Handles[ordinal],row.HasClient?row.Client:row.Bounds,budgetMs,out elapsed);
        byte[] bytes=Encoding.UTF8.GetBytes(json);
        output.Write(bytes,0,bytes.Length); output.Flush();
    }
    [MTAThread] static int Main(string[] args) {
        IntPtr adapter=IntPtr.Zero, device=IntPtr.Zero, context=IntPtr.Zero, dxgi=IntPtr.Zero, inspectable=IntPtr.Zero, itemPtr=IntPtr.Zero, staging=IntPtr.Zero;
        Direct3D11CaptureFramePool pool=null; GraphicsCaptureSession session=null; IDirect3DDevice projectedDevice=null;
        CursorPainter painter=null;
        AutoResetEvent arrived=new AutoResetEvent(false);
        try {
            var input=Console.OpenStandardInput(); var output=Console.OpenStandardOutput();
            if (args.Length==1 && args[0]=="--self-test") { Write(output,2,2,1,true,new byte[] {1,2,3,255,4,5,6,255,7,8,9,255,10,11,12,255}); return 0; }
            if (args.Length==1 && args[0]=="--window-regions-self-test") {
                // Same limited exit as the live metadata query: the in-memory self-test leaves a
                // deliberately stuck background thread behind, and the process must not wait for it.
                int selfTestCode=WindowRegionSelfTest.Run(output);
                Environment.Exit(selfTestCode);
            }
            if (args.Length>0 && args[0]=="--window-regions-report") {
                uint ownPid;
                if (args.Length<2 || !uint.TryParse(args[1],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out ownPid) || ownPid==0) throw new Exception("invalid-arguments");
                var ordinals=new List<int>();
                for (int i=2;i<args.Length;i++) {
                    int ordinal;
                    if (!int.TryParse(args[i],out ordinal) || ordinal<0) throw new Exception("invalid-arguments");
                    ordinals.Add(ordinal);
                }
                WriteWindowRegionsReport(output,ownPid,ordinals);
                Environment.Exit(0);
                return 0;
            }
            if (args.Length>0 && args[0]=="--window-regions-uia-probe") {
                uint ownPid;
                if (args.Length<3 || !uint.TryParse(args[1],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out ownPid) || ownPid==0) throw new Exception("invalid-arguments");
                WriteUiaPanelProbe(output,ownPid,args);
                Environment.Exit(0);
                return 0;
            }
            if (args.Length>0 && args[0]=="--window-regions-msaa-report") {
                uint ownPid;
                if (args.Length<2 || !uint.TryParse(args[1],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out ownPid) || ownPid==0) throw new Exception("invalid-arguments");
                WriteMsaaReport(output,ownPid,args);
                // The report is flushed before the exit: a provider may still hold a background STA.
                Environment.Exit(0);
                return 0;
            }
            if (args.Length>0 && args[0]=="--window-regions-msaa") {
                uint ownPid;
                if (args.Length<2 || !uint.TryParse(args[1],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out ownPid) || ownPid==0) throw new Exception("invalid-arguments");
                MsaaWindowRegionQuery.Write(output,ownPid,args);
                // A provider may be stuck on a background STA; after the bounded payload is flushed,
                // exit rather than waiting for that COM call to return.
                Environment.Exit(0);
                return 0;
            }
            if (args.Length>0 && args[0]=="--window-regions") {
                uint ownPid;
                if (args.Length!=2 || !uint.TryParse(args[1],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out ownPid) || ownPid==0) throw new Exception("invalid-arguments");
                WriteWindowRegions(output,ownPid);
                // Fast metadata-only branch: no accessibility provider work can delay this payload.
                Environment.Exit(0);
                return 0;
            }
            // Read-only monitor rectangle query: must stay before GraphicsCaptureSession/D3D/pixel buffers.
            // The hint only selects the monitor (MonitorFromRect) and is never used as a capture region.
            if (args.Length==5 && (args[0]=="--monitor-info" || args[0]=="--workarea-info")) {
                bool wantWork=args[0]=="--workarea-info";
                int hintX, hintY, hintWidth, hintHeight;
                if (!int.TryParse(args[1],out hintX) || !int.TryParse(args[2],out hintY) || !int.TryParse(args[3],out hintWidth) || !int.TryParse(args[4],out hintHeight)) throw new Exception("invalid-arguments");
                if (Math.Abs((long)hintX)>1000000L || Math.Abs((long)hintY)>1000000L || hintWidth<1 || hintHeight<1 ||
                    hintWidth>4000000 || hintHeight>4000000 || (long)hintWidth*hintHeight>10000000000000L) throw new Exception("invalid-region");
                if (SetThreadDpiAwarenessContext(new IntPtr(-4))==IntPtr.Zero) throw new Exception("dpi-context-failed");
                var hint=new Rect {Left=hintX,Top=hintY,Right=hintX+hintWidth,Bottom=hintY+hintHeight};
                IntPtr hintMonitor=MonitorFromRect(ref hint,0);
                var hintInfo=new MonitorInfo {Size=Marshal.SizeOf(typeof(MonitorInfo))};
                if (hintMonitor==IntPtr.Zero || !GetMonitorInfo(hintMonitor,ref hintInfo)) throw new Exception("monitor-not-found");
                // Work is reported by the same monitor record; never moved or adjusted here.
                WriteMonitorInfo(output,wantWork ? hintInfo.Work : hintInfo.Monitor);
                return 0;
            }
            // Fit our own nonce-identified windows to physical monitor geometry. Hidden fits remain
            // hidden-only; the separate mask recovery requires a visible window. All modes check
            // PID, nonce and monitor before any move; no activation, z-order change or capture.
            if (args.Length==8 && (args[0]=="--fit-selection-window" || args[0]=="--fit-hidden-window" || args[0]=="--check-selection-window" || args[0]=="--fit-visible-mask-window")) {
                // Visible recovery is a separate, monitor-only mode; the original fit remains hidden-only.
                bool checkOnly=args[0]=="--check-selection-window";
                bool visibleMask=args[0]=="--fit-visible-mask-window";
                bool exactMonitor=args[0]=="--fit-selection-window" || checkOnly || visibleMask;
                ulong rawHandle; uint ownerPid;
                int fitX, fitY, fitWidth, fitHeight;
                if (!ulong.TryParse(args[1],out rawHandle) || rawHandle==0) throw new Exception("invalid-window");
                if (!uint.TryParse(args[2],out ownerPid) || ownerPid==0) throw new Exception("invalid-owner");
                string nonce=args[3];
                if (nonce.Length!=32) throw new Exception("invalid-nonce");
                for (int i=0;i<nonce.Length;i++) if (!((nonce[i]>='0'&&nonce[i]<='9')||(nonce[i]>='a'&&nonce[i]<='f'))) throw new Exception("invalid-nonce");
                if (!int.TryParse(args[4],out fitX) || !int.TryParse(args[5],out fitY) || !int.TryParse(args[6],out fitWidth) || !int.TryParse(args[7],out fitHeight)) throw new Exception("invalid-arguments");
                if (Math.Abs((long)fitX)>1000000L || Math.Abs((long)fitY)>1000000L || fitWidth<1 || fitHeight<1 ||
                    fitWidth>4000000 || fitHeight>4000000 || (long)fitWidth*fitHeight>36000000L) throw new Exception("invalid-region");
                if (SetThreadDpiAwarenessContext(new IntPtr(-4))==IntPtr.Zero) throw new Exception("dpi-context-failed");
                IntPtr window=unchecked((IntPtr)(long)rawHandle);
                if (!IsWindow(window)) throw new Exception("window-not-found");
                uint windowPid; GetWindowThreadProcessId(window,out windowPid);
                if (windowPid!=ownerPid) throw new Exception("owner-mismatch");
                if (visibleMask && !IsWindowVisible(window)) throw new Exception("window-not-visible");
                if (!checkOnly && !visibleMask && IsWindowVisible(window)) throw new Exception("window-visible");
                // A recycled HWND of the same process must not be resized: the title must carry our one-shot nonce.
                var title=new StringBuilder(64); int titleLength=GetWindowText(window,title,64);
                if (titleLength!=nonce.Length || !String.Equals(title.ToString(),nonce,StringComparison.Ordinal)) throw new Exception("window-identity-mismatch");
                var target=new Rect {Left=fitX,Top=fitY,Right=fitX+fitWidth,Bottom=fitY+fitHeight};
                IntPtr windowMonitor=MonitorFromWindow(window,0);
                var windowInfo=new MonitorInfo {Size=Marshal.SizeOf(typeof(MonitorInfo))};
                if (windowMonitor==IntPtr.Zero || !GetMonitorInfo(windowMonitor,ref windowInfo)) throw new Exception("monitor-mismatch");
                // Selection/mask must cover the monitor exactly; a bar sub-rect must stay fully inside it.
                if (exactMonitor) {
                    if (!Same(windowInfo.Monitor,target)) throw new Exception("monitor-mismatch");
                } else if (fitX<windowInfo.Monitor.Left || fitY<windowInfo.Monitor.Top ||
                           fitX+fitWidth>windowInfo.Monitor.Right || fitY+fitHeight>windowInfo.Monitor.Bottom) throw new Exception("region-outside-monitor");
                // SWP_NOSENDCHANGING must stay: a non-resizable Electron window clamps WM_WINDOWPOSCHANGING
                // and silently keeps its old size, so a plain SetWindowPos reports success but changes nothing.
                if (!checkOnly && !SetWindowPos(window,IntPtr.Zero,fitX,fitY,fitWidth,fitHeight,0x0010|0x0004|0x0200|0x0400)) throw new Exception("window-move-failed");
                Rect actual; if (!GetWindowRect(window,out actual) || !Same(actual,target)) throw new Exception("window-rect-mismatch");
                if (checkOnly || visibleMask) {
                    // The page's viewport is mapped over the client, not the outer frame.
                    Rect client; if (!GetClientRect(window,out client)) throw new Exception("client-rect-unavailable");
                    var a=new Point {X=client.Left,Y=client.Top}; var b=new Point {X=client.Right,Y=client.Bottom};
                    if (!ClientToScreen(window,ref a) || !ClientToScreen(window,ref b) ||
                        !Same(new Rect {Left=a.X,Top=a.Y,Right=b.X,Bottom=b.Y},target)) throw new Exception("client-rect-mismatch");
                }
                WriteMonitorInfo(output,actual);
                return 0;
            }
            // Cross-monitor single window: one hidden window covering every monitor. The target must be the
            // whole desktop union computed from the real monitor rectangles under PMv2 — never an arbitrary
            // enclosing rectangle and never a tolerance. --check-desktop-window only reads the window back,
            // so a Chromium-side resize after load is detectable instead of being silently re-applied.
            if (args.Length==8 && (args[0]=="--fit-desktop-window" || args[0]=="--check-desktop-window")) {
                bool move=args[0]=="--fit-desktop-window";
                ulong rawHandle; uint ownerPid;
                int fitX, fitY, fitWidth, fitHeight;
                if (!ulong.TryParse(args[1],out rawHandle) || rawHandle==0) throw new Exception("invalid-window");
                if (!uint.TryParse(args[2],out ownerPid) || ownerPid==0) throw new Exception("invalid-owner");
                string nonce=args[3];
                if (nonce.Length!=32) throw new Exception("invalid-nonce");
                for (int i=0;i<nonce.Length;i++) if (!((nonce[i]>='0'&&nonce[i]<='9')||(nonce[i]>='a'&&nonce[i]<='f'))) throw new Exception("invalid-nonce");
                if (!int.TryParse(args[4],out fitX) || !int.TryParse(args[5],out fitY) || !int.TryParse(args[6],out fitWidth) || !int.TryParse(args[7],out fitHeight)) throw new Exception("invalid-arguments");
                if (Math.Abs((long)fitX)>1000000L || Math.Abs((long)fitY)>1000000L || fitWidth<1 || fitHeight<1 ||
                    fitWidth>1000000 || fitHeight>1000000 || (long)fitWidth*fitHeight>36000000L) throw new Exception("invalid-region");
                if (SetThreadDpiAwarenessContext(new IntPtr(-4))==IntPtr.Zero) throw new Exception("dpi-context-failed");
                IntPtr window=unchecked((IntPtr)(long)rawHandle);
                if (!IsWindow(window)) throw new Exception("window-not-found");
                uint windowPid; GetWindowThreadProcessId(window,out windowPid);
                if (windowPid!=ownerPid) throw new Exception("owner-mismatch");
                if (IsWindowVisible(window)) throw new Exception("window-visible");
                var title=new StringBuilder(64); int titleLength=GetWindowText(window,title,64);
                if (titleLength!=nonce.Length || !String.Equals(title.ToString(),nonce,StringComparison.Ordinal)) throw new Exception("window-identity-mismatch");
                var target=new Rect {Left=fitX,Top=fitY,Right=fitX+fitWidth,Bottom=fitY+fitHeight};
                if (!Same(DesktopUnion(),target)) throw new Exception("target-not-desktop-union");
                if (move && !SetWindowPos(window,IntPtr.Zero,fitX,fitY,fitWidth,fitHeight,0x0010|0x0004|0x0200|0x0400)) throw new Exception("window-move-failed");
                Rect actual; if (!GetWindowRect(window,out actual) || !Same(actual,target)) throw new Exception("window-rect-mismatch");
                WriteMonitorInfo(output,actual);
                return 0;
            }
            // Explicit budgets keep the existing GIF and snapshot protocols unchanged.
            bool lazy=args.Length==5 && args[4]=="--snapshot-lazy";
            bool snapshot=args.Length==5 && (args[4]=="--snapshot" || lazy);
            bool video=args.Length==5 && args[4]=="--video";
            bool recording=video || (args.Length==5 && args[4]=="--record");
            if (args.Length!=4 && !snapshot && !recording) throw new Exception("invalid-arguments");
            int x, y, width, height;
            if (!int.TryParse(args[0],out x) || !int.TryParse(args[1],out y) || !int.TryParse(args[2],out width) || !int.TryParse(args[3],out height)) throw new Exception("invalid-arguments");
            long limit=video ? 3840L*2160 : recording ? 4000000L : snapshot ? 36000000L : 16000000L;
            if (Math.Abs((long)x)>1000000 || Math.Abs((long)y)>1000000 || width<1 || height<1 || (long)width*height>limit ||
                (recording && (width>4096 || height>4096))) throw new Exception("invalid-region");
            if (SetThreadDpiAwarenessContext(new IntPtr(-4))==IntPtr.Zero) throw new Exception("dpi-context-failed");
            if (!GraphicsCaptureSession.IsSupported()) throw new Exception("wgc-not-supported");
            var roi=new Rect {Left=x,Top=y,Right=x+width,Bottom=y+height};
            IntPtr monitor=MonitorFromRect(ref roi,0);
            var initial=new MonitorInfo {Size=Marshal.SizeOf(typeof(MonitorInfo))};
            if (monitor==IntPtr.Zero || !GetMonitorInfo(monitor,ref initial) || x<initial.Monitor.Left || y<initial.Monitor.Top || x+width>initial.Monitor.Right || y+height>initial.Monitor.Bottom) throw new Exception("region-outside-monitor");
            adapter=AdapterFor(monitor); uint featureLevel;
            Marshal.ThrowExceptionForHR(D3D11CreateDevice(adapter,0,IntPtr.Zero,0x20,IntPtr.Zero,0,7,out device,out featureLevel,out context));
            var dxgiIid=new Guid("54ec77fa-1377-44e6-8c32-88fd5f44c84c");
            Marshal.ThrowExceptionForHR(Marshal.QueryInterface(device,ref dxgiIid,out dxgi));
            Marshal.ThrowExceptionForHR(CreateDirect3D11DeviceFromDXGIDevice(dxgi,out inspectable));
            projectedDevice=(IDirect3DDevice)Marshal.GetObjectForIUnknown(inspectable);
            var factory=(CaptureInterop)WindowsRuntimeMarshal.GetActivationFactory(typeof(GraphicsCaptureItem));
            var itemIid=new Guid("79c3f95b-31f7-4ec2-a464-632ef5d30760");
            factory.CreateForMonitor(monitor,ref itemIid,out itemPtr);
            var item=(GraphicsCaptureItem)Marshal.GetObjectForIUnknown(itemPtr);
            int frameWidth=initial.Monitor.Right-initial.Monitor.Left, frameHeight=initial.Monitor.Bottom-initial.Monitor.Top;
            if (item.Size.Width!=frameWidth || item.Size.Height!=frameHeight) throw new Exception("capture-size-mismatch");
            // Hoisted so the lazy path can fill them on the first N instead of at spawn time.
            int captureClosed=0;
            item.Closed+=(sender,eventArgs)=>Interlocked.Exchange(ref captureClosed,1);
            bool captureStarted=false;
            CopyRegion copy=null; MapTexture map=null; UnmapTexture unmap=null;
            Box box=default(Box);
            Guid textureIid=new Guid("6f15aaf2-d208-4e89-9ab4-489535d34f9c");
            byte[] rgba=null; byte[] canvas=null; bool haveFrame=false; uint sequence=0;
            if (recording) painter=new CursorPainter();
            string desktopName=DesktopName(GetThreadDesktop(GetCurrentThreadId()));
            DeviceStatus deviceStatus=null;
            if (!lazy) {
                pool=Direct3D11CaptureFramePool.CreateFreeThreaded(projectedDevice,DirectXPixelFormat.B8G8R8A8UIntNormalized,2,item.Size);
                pool.FrameArrived+=(sender,eventArgs)=> { try { arrived.Set(); } catch (ObjectDisposedException) { } };
                session=pool.CreateCaptureSession(item);
                ConfigureSession(session, recording);
                var desc=new TextureDesc {Width=(uint)width,Height=(uint)height,MipLevels=1,ArraySize=1,Format=87,SampleCount=1,Usage=3,CPUAccessFlags=0x20000};
                Marshal.ThrowExceptionForHR(Method<CreateTexture>(device,5)(device,ref desc,IntPtr.Zero,out staging));
                copy=Method<CopyRegion>(context,46); map=Method<MapTexture>(context,14); unmap=Method<UnmapTexture>(context,15);
                box=new Box {Left=(uint)(x-initial.Monitor.Left),Top=(uint)(y-initial.Monitor.Top),Right=(uint)(x-initial.Monitor.Left+width),Bottom=(uint)(y-initial.Monitor.Top+height),Back=1};
                rgba=new byte[checked(width*height*4)];
                deviceStatus=Method<DeviceStatus>(device,39);
                session.StartCapture();
                captureStarted=true;
                // 录制时先在选区上盖一层透明叠加窗，屏上也能看见光带与脉冲。
                if (painter!=null && !video) painter.EnableOverlay(x,y,width,height);
            }
            int command;
            while ((command=input.ReadByte())>=0 && command!=81) {
                if (command!=78) throw new Exception("invalid-command");
                // Lazy snapshot: nothing above this point created a frame pool/session/staging buffer or started capture.
                if (!captureStarted) {
                    if (Interlocked.CompareExchange(ref captureClosed,0,0)!=0) throw new Exception("capture-item-closed");
                    pool=Direct3D11CaptureFramePool.CreateFreeThreaded(projectedDevice,DirectXPixelFormat.B8G8R8A8UIntNormalized,2,item.Size);
                    pool.FrameArrived+=(sender,eventArgs)=> { try { arrived.Set(); } catch (ObjectDisposedException) { } };
                    session=pool.CreateCaptureSession(item);
                    ConfigureSession(session, recording);
                    var lazyDesc=new TextureDesc {Width=(uint)width,Height=(uint)height,MipLevels=1,ArraySize=1,Format=87,SampleCount=1,Usage=3,CPUAccessFlags=0x20000};
                    Marshal.ThrowExceptionForHR(Method<CreateTexture>(device,5)(device,ref lazyDesc,IntPtr.Zero,out staging));
                    copy=Method<CopyRegion>(context,46); map=Method<MapTexture>(context,14); unmap=Method<UnmapTexture>(context,15);
                    box=new Box {Left=(uint)(x-initial.Monitor.Left),Top=(uint)(y-initial.Monitor.Top),Right=(uint)(x-initial.Monitor.Left+width),Bottom=(uint)(y-initial.Monitor.Top+height),Back=1};
                    rgba=new byte[checked(width*height*4)];
                    deviceStatus=Method<DeviceStatus>(device,39);
                    session.StartCapture();
                    captureStarted=true;
                }
                CheckInputDesktop(desktopName);
                if (Interlocked.CompareExchange(ref captureClosed,0,0)!=0) throw new Exception("capture-item-closed");
                Marshal.ThrowExceptionForHR(deviceStatus(device));
                var current=new MonitorInfo {Size=initial.Size};
                if (!GetMonitorInfo(monitor,ref current) || !Same(current.Monitor,initial.Monitor)) throw new Exception("monitor-changed");
                Direct3D11CaptureFrame frame=pool.TryGetNextFrame();
                if (!haveFrame) {
                    var deadline=Stopwatch.StartNew();
                    while (frame==null && deadline.ElapsedMilliseconds<8000) { arrived.WaitOne(100); frame=pool.TryGetNextFrame(); }
                    if (frame==null) throw new Exception("first-frame-timeout");
                }
                // Drain at most the bounded pool, retaining the newest available complete frame.
                for (int i=0;i<3;i++) { var next=pool.TryGetNextFrame(); if (next==null) break; if (frame!=null) frame.Dispose(); frame=next; }
                if (frame!=null) using (frame) {
                    if (frame.ContentSize.Width!=frameWidth || frame.ContentSize.Height!=frameHeight) throw new Exception("capture-size-changed");
                    IntPtr texture=IntPtr.Zero;
                    try {
                        ((SurfaceInterop)frame.Surface).GetInterface(ref textureIid,out texture);
                        copy(context,staging,0,0,0,0,texture,0,ref box);
                        Mapped mapped; Marshal.ThrowExceptionForHR(map(context,staging,0,1,0,out mapped));
                        try {
                            if (mapped.Data==IntPtr.Zero || mapped.RowPitch<(uint)width*4 || mapped.RowPitch>int.MaxValue) throw new Exception("invalid-row-pitch");
                            for (int row=0;row<height;row++) Marshal.Copy(IntPtr.Add(mapped.Data,checked(row*(int)mapped.RowPitch)),rgba,row*width*4,width*4);
                        } finally { unmap(context,staging,0); }
                        for (int i=0;i<rgba.Length;i+=4) { byte b=rgba[i]; rgba[i]=rgba[i+2]; rgba[i+2]=b; rgba[i+3]=255; }
                        // 录制帧留一份不含指针的底子：指针静止而鼠标移动时还得用它重画一帧。
                        if (painter!=null) {
                            if (canvas==null) canvas=new byte[rgba.Length];
                            Buffer.BlockCopy(rgba,0,canvas,0,rgba.Length);
                        }
                        Marshal.ThrowExceptionForHR(deviceStatus(device));
                        haveFrame=true;
                    } finally { Release(ref texture); }
                }
                CheckInputDesktop(desktopName);
                // Unchanged/temporarily quiet WGC: explicitly report no frame, never send a cached image as a new capture.
                // 录制例外：鼠标在静止画面上移动不会让桌面产生新帧，这时得用上一帧底子重画指针再发一帧。
                bool fresh=frame!=null;
                if (painter!=null && haveFrame) {
                    bool moved=painter.Track();
                    // 桌面静止而指针在动，或光带/脉冲还在衰减：用底帧重画一帧，动画才连得上。
                    if (!fresh && (moved || painter.Animating) && canvas!=null) { fresh=true; Buffer.BlockCopy(canvas,0,rgba,0,rgba.Length); }
                    if (fresh && video) painter.ComposePointer(rgba,width,height,x,y);
                    else if (fresh) painter.Compose(rgba,width,height,x,y);
                    if (!video && (moved || painter.Animating)) painter.PushOverlay();
                }
                if (fresh) sequence=checked(sequence+1);
                if (video) WriteVideo(output,width,height,sequence,fresh,rgba); else Write(output,width,height,sequence,fresh,rgba);
            }
            return 0;
        } catch (Exception error) { Console.Error.WriteLine("capture-helper:"+error.GetType().Name+":"+error.Message); return 1; }
        finally {
            if (painter!=null) painter.Dispose();
            if (session!=null) session.Dispose(); if (pool!=null) pool.Dispose();
            // Dispose the frame pool before releasing the D3D resources backing it.
            if (projectedDevice!=null) projectedDevice.Dispose();
            Release(ref staging); Release(ref itemPtr); Release(ref inspectable); Release(ref dxgi); Release(ref context); Release(ref device); Release(ref adapter);
            arrived.Dispose();
        }
    }
}

// 滚轮只有事件、没有“按住”状态，所以录制期间挂一个低级鼠标钩子（WH_MOUSE_LL）把滚动量
// 累加成单调计数：回调里只做一次加法并原样往下传，不拦截、不注入、不读内容、不落盘。
// 挂不上就退化成“没有滚轮效果”，位置与点击照旧。
static class WheelFeed {
    const int WH_MOUSE_LL=14;
    const int WM_MOUSEWHEEL=0x020A, WM_MOUSEHWHEEL=0x020E;
    delegate IntPtr LowLevelMouseProc(int code, IntPtr wParam, IntPtr lParam);
    [StructLayout(LayoutKind.Sequential)] struct MouseHookData { public Point Pt; public uint MouseData; public uint Flags; public uint Time; public IntPtr ExtraInfo; }
    [StructLayout(LayoutKind.Sequential)] struct HookMessage { public IntPtr Hwnd; public uint Message; public IntPtr WParam; public IntPtr LParam; public uint Time; public Point Pt; }

    [DllImport("user32.dll")] static extern IntPtr SetWindowsHookExW(int idHook, LowLevelMouseProc callback, IntPtr module, uint threadId);
    [DllImport("user32.dll")] static extern bool UnhookWindowsHookEx(IntPtr hook);
    [DllImport("user32.dll")] static extern IntPtr CallNextHookEx(IntPtr hook, int code, IntPtr wParam, IntPtr lParam);
    [DllImport("kernel32.dll")] static extern IntPtr GetModuleHandleW(string name);
    [DllImport("user32.dll")] static extern int GetMessageW(out HookMessage msg, IntPtr hwnd, uint min, uint max);
    [DllImport("user32.dll")] static extern IntPtr TranslateMessage(ref HookMessage msg);
    [DllImport("user32.dll")] static extern IntPtr DispatchMessageW(ref HookMessage msg);

    static readonly object Gate=new object();
    static LowLevelMouseProc callback;      // 必须留引用，否则委托被回收后钩子回调会崩
    static bool started;
    static long vertical, horizontal;       // 一格 WHEEL_DELTA=120，向上/向右为正

    public static long Vertical { get { return Interlocked.Read(ref vertical); } }
    public static long Horizontal { get { return Interlocked.Read(ref horizontal); } }

    static IntPtr OnMouse(int code, IntPtr wParam, IntPtr lParam) {
        if (code>=0) {
            int message=wParam.ToInt32();
            if (message==WM_MOUSEWHEEL || message==WM_MOUSEHWHEEL) {
                var data=(MouseHookData)Marshal.PtrToStructure(lParam,typeof(MouseHookData));
                // mouseData 高 16 位是有符号滚动量；向下/向左为负。
                int delta=(short)((data.MouseData >> 16) & 0xFFFF);
                if (delta!=0) {
                    if (message==WM_MOUSEWHEEL) Interlocked.Add(ref vertical,delta);
                    else Interlocked.Add(ref horizontal,delta);
                }
            }
        }
        return CallNextHookEx(IntPtr.Zero,code,wParam,lParam);
    }

    // 低级钩子要一个会跑消息循环的线程才会回调。
    public static void Start() {
        lock (Gate) {
            if (started) return;
            started=true;
            var thread=new Thread(() => {
                callback=OnMouse;
                var hook=SetWindowsHookExW(WH_MOUSE_LL,callback,GetModuleHandleW(null),0);
                if (hook==IntPtr.Zero) return;
                HookMessage msg;
                while (GetMessageW(out msg,IntPtr.Zero,0,0)>0) {
                    TranslateMessage(ref msg);
                    DispatchMessageW(ref msg);
                }
                UnhookWindowsHookEx(hook);
            });
            thread.IsBackground=true;
            thread.Start();
        }
    }
}

// 键盘：录制期间挂一个低级键盘钩子，只维护「当前按住的 VK 码列表」和一个变化序号。
// 不记录按键历史、不写文件、不拦不改。与 cursor-tracker.cs 里的 Keys 是同一套，两个 helper 各自编译。
static class KeyFeed {
    const int WH_KEYBOARD_LL = 13;
    const int WM_KEYDOWN = 0x0100, WM_KEYUP = 0x0101, WM_SYSKEYDOWN = 0x0104, WM_SYSKEYUP = 0x0105;

    [StructLayout(LayoutKind.Sequential)] struct KBDLLHOOKSTRUCT { public uint vkCode, scanCode, flags, time; public IntPtr dwExtraInfo; }
    [StructLayout(LayoutKind.Sequential)] struct KEYMSG { public IntPtr hwnd; public uint message; public IntPtr wParam, lParam; public uint time; public int x, y; }

    [DllImport("user32.dll")] static extern IntPtr SetWindowsHookExW(int idHook, LowLevelKeyboardProc callback, IntPtr module, uint threadId);
    [DllImport("user32.dll")] static extern bool UnhookWindowsHookEx(IntPtr hook);
    [DllImport("user32.dll")] static extern IntPtr CallNextHookEx(IntPtr hook, int code, IntPtr wParam, IntPtr lParam);
    [DllImport("kernel32.dll")] static extern IntPtr GetModuleHandleW(string name);
    [DllImport("user32.dll")] static extern int GetMessageW(out KEYMSG msg, IntPtr hwnd, uint min, uint max);
    [DllImport("user32.dll")] static extern IntPtr TranslateMessage(ref KEYMSG msg);
    [DllImport("user32.dll")] static extern IntPtr DispatchMessageW(ref KEYMSG msg);

    delegate IntPtr LowLevelKeyboardProc(int code, IntPtr wParam, IntPtr lParam);

    static LowLevelKeyboardProc callback;      // 必须留引用，否则委托被回收后钩子回调会崩
    static readonly object gate = new object();
    static readonly List<int> held = new List<int>();
    static long seq;

    public static void Start() {
        var thread = new Thread(() => {
            callback = OnKey;
            var hook = SetWindowsHookExW(WH_KEYBOARD_LL, callback, GetModuleHandleW(null), 0);
            if (hook == IntPtr.Zero) return;
            KEYMSG msg;
            while (GetMessageW(out msg, IntPtr.Zero, 0, 0) > 0) {
                TranslateMessage(ref msg);
                DispatchMessageW(ref msg);
            }
            UnhookWindowsHookEx(hook);
        });
        thread.IsBackground = true;
        thread.Start();
    }

    // 序号和按住列表一起取，读到的两样才对得上。空集合给 -。
    public static string Snapshot(out long serial) {
        lock (gate) {
            serial = seq;
            if (held.Count == 0) return "-";
            var parts = new string[held.Count];
            for (int i = 0; i < held.Count; i++) parts[i] = held[i].ToString(System.Globalization.CultureInfo.InvariantCulture);
            return String.Join(",", parts);
        }
    }

    static IntPtr OnKey(int code, IntPtr wParam, IntPtr lParam) {
        if (code >= 0) {
            int message = wParam.ToInt32();
            bool down = message == WM_KEYDOWN || message == WM_SYSKEYDOWN;
            bool up = message == WM_KEYUP || message == WM_SYSKEYUP;
            if (down || up) {
                var data = (KBDLLHOOKSTRUCT)Marshal.PtrToStructure(lParam, typeof(KBDLLHOOKSTRUCT));
                int vk = (int)data.vkCode;
                lock (gate) {
                    int index = held.IndexOf(vk);
                    if (down) { if (index < 0) { held.Add(vk); seq++; } }
                    else if (index >= 0) { held.RemoveAt(index); seq++; }
                }
            }
        }
        // 原样往下传：只看，不吞。
        return CallNextHookEx(IntPtr.Zero, code, wParam, lParam);
    }
}

// 一颗键帽：显示的文字，以及它是不是修饰键（修饰键的字用草绿分开）。
struct KeyCap { public string Name; public bool Mod; }

// VK 码到人看的名字。表与 renderer/cursor-effects.mjs 的 keyName 一致，一边改就得两边一起改。
static class KeyText {
    static readonly string[] MOD_ORDER = { "Ctrl", "Shift", "Alt", "Win" };
    const int KEY_MAX = 4;

    static bool IsModifier(int vk) {
        return vk==0x11 || vk==0xa2 || vk==0xa3 || vk==0x10 || vk==0xa0 || vk==0xa1 ||
               vk==0x12 || vk==0xa4 || vk==0xa5 || vk==0x5b || vk==0x5c;
    }

    static string ModifierName(int vk) {
        if (vk==0x11 || vk==0xa2 || vk==0xa3) return "Ctrl";
        if (vk==0x10 || vk==0xa0 || vk==0xa1) return "Shift";
        if (vk==0x12 || vk==0xa4 || vk==0xa5) return "Alt";
        return "Win";
    }

    // 不认识的键返回空：宁可不显示，也不要在画面上打乱码。
    public static string Name(int vk) {
        if (vk>=0x41 && vk<=0x5a) return ((char)vk).ToString();
        if (vk>=0x30 && vk<=0x39) return ((char)vk).ToString();
        if (vk>=0x60 && vk<=0x69) return "Num " + (vk-0x60);
        if (vk>=0x70 && vk<=0x87) return "F" + (vk-0x6f);
        switch (vk) {
            case 0x08: return "Backspace";
            case 0x09: return "Tab";
            case 0x0d: return "Enter";
            case 0x13: return "Pause";
            case 0x14: return "CapsLock";
            case 0x1b: return "Esc";
            case 0x20: return "Space";
            case 0x21: return "PageUp";
            case 0x22: return "PageDown";
            case 0x23: return "End";
            case 0x24: return "Home";
            case 0x25: return "←";
            case 0x26: return "↑";
            case 0x27: return "→";
            case 0x28: return "↓";
            case 0x2c: return "PrintScreen";
            case 0x2d: return "Insert";
            case 0x2e: return "Delete";
            case 0x5d: return "Menu";
            case 0x90: return "NumLock";
            case 0x91: return "ScrollLock";
            case 0x6a: return "Num *";
            case 0x6b: return "Num +";
            case 0x6d: return "Num -";
            case 0x6e: return "Num .";
            case 0x6f: return "Num /";
            case 0xba: return ";";
            case 0xbb: return "=";
            case 0xbc: return ",";
            case 0xbd: return "-";
            case 0xbe: return ".";
            case 0xbf: return "/";
            case 0xc0: return "`";
            case 0xdb: return "[";
            case 0xdc: return "\\";
            case 0xdd: return "]";
            case 0xde: return "'";
        }
        return "";
    }

    // 按住的一组键排成一颗颗键帽，修饰键在前按固定次序，其余按按下顺序。
    // 名字与顺序和 renderer/cursor-effects.mjs 的 keyCaps 一致。
    public static List<KeyCap> Caps(string held) {
        var list = new List<KeyCap>();
        if (String.IsNullOrEmpty(held) || held == "-") return list;
        var codes = new List<int>();
        foreach (var part in held.Split(',')) {
            int vk;
            if (int.TryParse(part, out vk)) codes.Add(vk);
        }
        foreach (var mod in MOD_ORDER) {
            foreach (var vk in codes) if (IsModifier(vk) && ModifierName(vk)==mod) { list.Add(new KeyCap { Name=mod, Mod=true }); break; }
        }
        foreach (var vk in codes) {
            if (IsModifier(vk)) continue;
            string name = Name(vk);
            if (name.Length!=0 && !HasName(list, name)) list.Add(new KeyCap { Name=name, Mod=false });
        }
        if (list.Count>KEY_MAX) {
            list = list.GetRange(0, KEY_MAX);
            list.Add(new KeyCap { Name="…", Mod=false });
        }
        return list;
    }

    static bool HasName(List<KeyCap> list, string name) {
        foreach (var cap in list) if (cap.Name==name) return true;
        return false;
    }

    // 同一组键的纯文字形式「Ctrl + Shift + S」。
    public static string Compose(string held) {
        var caps = Caps(held);
        if (caps.Count==0) return "";
        var names = new string[caps.Count];
        for (int i=0;i<caps.Count;i++) names[i]=caps[i].Name;
        return String.Join(" + ", names);
    }
}

// 按键标签的位图：用 GDI+ 画一次（一颗颗白底圆角片 + 投影 + 石墨色字），读成 BGRA 缓存，
// 之后每帧只做 alpha 混合。键变了才重画，打字时光是混像素，不做文字排版。
// 尺寸、颜色、间距与 renderer/cursor-effects.mjs 的 CAP_* 一致，改一处就得两边一起改。
class KeyLabel {
    // 尺寸跟着录制面积走：短边 470px 算 1 倍，小的不低于 0.85，大的封顶 1.9。
    const int BASE_H = 34;
    const int SCALE_REF = 470;
    const double SCALE_MIN = 0.85;
    const double SCALE_MAX = 1.9;
    const float TILT = 1.4f;       // 每段各自歪一点，左右交替
    static readonly Drawing.Color TAPE = Drawing.Color.FromArgb(245, 240, 224, 187);
    static readonly Drawing.Color TAPE_MOD = Drawing.Color.FromArgb(242, 190, 216, 188);
    static readonly Drawing.Color EDGE = Drawing.Color.FromArgb(117, 112, 90, 56);
    static readonly Drawing.Color INK = Drawing.Color.FromArgb(247, 58, 48, 36);
    static readonly Drawing.Color SHADOW = Drawing.Color.FromArgb(82, 58, 44, 24);

    // 手写体优先：Segoe Print 是 Windows 自带的手写印刷体，Ink Free 更随意，都没有就退楷体。
    static string fontFamilyCache;
    static string FontFamily {
        get {
            if (fontFamilyCache==null) {
                var wanted = new[] { "Segoe Print", "Ink Free", "KaiTi", "Microsoft YaHei UI" };
                var names = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
                try {
                    using (var installed = new DrawingText.InstalledFontCollection()) {
                        foreach (var family in installed.Families) names.Add(family.Name);
                    }
                } catch { }
                fontFamilyCache = "Microsoft YaHei UI";
                foreach (var want in wanted) if (names.Contains(want)) { fontFamilyCache=want; break; }
            }
            return fontFamilyCache;
        }
    }

    List<KeyCap> caps = new List<KeyCap>();
    byte[] pixels;
    int width, height;
    int margin = 12;
    int frameShort = SCALE_REF;
    int capHeight = BASE_H;

    public bool HasText { get { return caps.Count!=0 && pixels!=null; } }
    public int Width { get { return width; } }
    public int Height { get { return height; } }
    // 位图四周给投影和歪角留的余地，定位时要减回去。
    public int Margin { get { return margin; } }
    public int CapHeight { get { return capHeight; } }

    // 录制面积变了（换选区/换窗口）就按新短边重算尺寸。
    public void UseFrame(int frameWidth, int frameHeight) {
        int shortSide = Math.Min(frameWidth, frameHeight);
        if (shortSide <= 0 || shortSide == frameShort) return;
        frameShort = shortSide;
        if (caps.Count!=0) Build();
    }

    public void Set(List<KeyCap> value) {
        var next = value ?? new List<KeyCap>();
        if (SameCaps(next, caps)) return;
        caps = next;
        pixels = null; width = 0; height = 0;
        if (caps.Count!=0) Build();
    }

    public void Clear() { Set(null); }

    static bool SameCaps(List<KeyCap> a, List<KeyCap> b) {
        if (a.Count!=b.Count) return false;
        for (int i=0;i<a.Count;i++) if (a[i].Name!=b[i].Name) return false;
        return true;
    }

    // 胶带轮廓：左右两端各三对小尖（撕口），上下是直的。尺寸跟着胶带高缩放。
    static Drawing2D.GraphicsPath TapePath(float x, float y, float w, float h, float notch, float inset) {
        const int teeth = 3;
        float step = h / (teeth * 2f);
        var points = new List<Drawing.PointF>();
        points.Add(new Drawing.PointF(x + inset, y));
        points.Add(new Drawing.PointF(x + w - inset, y));
        for (int i = 0; i < teeth * 2; i++) {
            float cut = (i % 2) == 1 ? notch : 0f;
            points.Add(new Drawing.PointF(x + w - inset + cut, y + step * (i + 1)));
        }
        points.Add(new Drawing.PointF(x + w - inset, y + h));
        points.Add(new Drawing.PointF(x + inset, y + h));
        for (int i = 0; i < teeth * 2; i++) {
            float cut = (i % 2) == 1 ? notch : 0f;
            points.Add(new Drawing.PointF(x + inset - cut, y + h - step * (i + 1)));
        }
        var path = new Drawing2D.GraphicsPath();
        path.AddPolygon(points.ToArray());
        return path;
    }

    void Build() {
        double scale = Math.Min(SCALE_MAX, Math.Max(SCALE_MIN, frameShort / (double)SCALE_REF));
        int capH = (int)Math.Round(BASE_H * scale);
        capHeight = capH;
        float fontPx = (float)Math.Round(capH * 0.5);
        int padX = (int)Math.Round(capH * 0.38);
        int minW = (int)Math.Round(capH * 0.87);
        int gap = Math.Max(3, (int)Math.Round(capH * 0.1));
        float notch = Math.Max(2.5f, capH * 0.09f);
        float inset = Math.Max(3f, capH * 0.1f);
        int shadowDy = Math.Max(2, (int)Math.Round(capH * 0.06));
        margin = Math.Max(9, (int)Math.Round(capH * 0.3)) + 3;
        using (var font = new Drawing.Font(FontFamily, fontPx, Drawing.FontStyle.Bold, Drawing.GraphicsUnit.Pixel))
        using (var format = new Drawing.StringFormat(Drawing.StringFormat.GenericTypographic)) {
            format.LineAlignment = Drawing.StringAlignment.Center;
            format.Alignment = Drawing.StringAlignment.Center;
            var widths = new int[caps.Count];
            var total = 0;
            using (var probe = new Drawing.Bitmap(1, 1))
            using (var probeGraphics = Drawing.Graphics.FromImage(probe)) {
                for (int i=0;i<caps.Count;i++) {
                    float textWidth = probeGraphics.MeasureString(caps[i].Name, font, Drawing.PointF.Empty, format).Width;
                    widths[i] = Math.Max(minW, (int)Math.Ceiling(textWidth) + padX*2);
                    total += widths[i];
                    if (i>0) total += gap;
                }
            }
            width = total + margin*2 + 4;          // 多留 4px：歪角会往外溢一点
            height = capH + margin*2 + shadowDy;
            using (var bmp = new Drawing.Bitmap(width, height, DrawingImaging.PixelFormat.Format32bppArgb)) {
                using (var g = Drawing.Graphics.FromImage(bmp)) {
                    g.SmoothingMode = Drawing2D.SmoothingMode.AntiAlias;
                    g.TextRenderingHint = DrawingText.TextRenderingHint.AntiAlias;
                    using (var edgePen = new Drawing.Pen(EDGE, Math.Max(1f, capH * 0.035f)))
                    {
                        edgePen.LineJoin = Drawing2D.LineJoin.Round;
                        int x = margin;
                        for (int i=0;i<caps.Count;i++) {
                            float cx = x + widths[i]/2f;
                            float cy = margin + capH/2f;
                            float deg = (i % 2) == 1 ? TILT*0.93f : -TILT;
                            float lx = -widths[i]/2f, ly = -capH/2f;
                            var state = g.Save();
                            g.TranslateTransform(cx, cy);
                            g.RotateTransform(deg);
                            // 影子：外圈淡一层、本体深一层，没有真模糊，靠两圈叠出柔和边。
                            using (var soft = new Drawing.SolidBrush(Drawing.Color.FromArgb(22, SHADOW)))
                            using (var path = TapePath(lx-2f, ly-2f+shadowDy, widths[i]+4f, capH+4f, notch, inset)) g.FillPath(soft, path);
                            using (var solid = new Drawing.SolidBrush(SHADOW))
                            using (var path = TapePath(lx, ly+shadowDy, widths[i], capH, notch, inset)) g.FillPath(solid, path);
                            using (var tape = new Drawing.SolidBrush(caps[i].Mod ? TAPE_MOD : TAPE))
                            using (var path = TapePath(lx, ly, widths[i], capH, notch, inset)) g.FillPath(tape, path);
                            // 边缘：奶油底上胶带和背景差不多亮，靠这一圈把它勾出来。
                            using (var path = TapePath(lx, ly, widths[i], capH, notch, inset)) g.DrawPath(edgePen, path);
                            using (var ink = new Drawing.SolidBrush(INK))
                                g.DrawString(caps[i].Name, font, ink, new Drawing.RectangleF(lx, ly, widths[i], capH), format);
                            g.Restore(state);
                            x += widths[i] + gap;
                        }
                    }
                }
                ReadPixels(bmp);
            }
        }
    }

    void ReadPixels(Drawing.Bitmap bmp) {
        pixels = new byte[width*height*4];
        var rect = new Drawing.Rectangle(0, 0, width, height);
        var data = bmp.LockBits(rect, DrawingImaging.ImageLockMode.ReadOnly, DrawingImaging.PixelFormat.Format32bppArgb);
        try {
            for (int y=0;y<height;y++) {
                Marshal.Copy((IntPtr)((long)data.Scan0 + (long)y*data.Stride), pixels, y*width*4, width*4);
            }
        } finally { bmp.UnlockBits(data); }
    }

    // 贴进不透明的录制帧：普通 source-over，越界直接裁。
    public void BlendInto(byte[] rgba, int fw, int fh, int left, int top, double opacity) {
        if (pixels==null || opacity<=0) return;
        if (opacity>1) opacity=1;
        for (int y=0;y<height;y++) {
            int dy=top+y;
            if (dy<0 || dy>=fh) continue;
            int sourceRow=y*width, targetRow=dy*fw;
            for (int x=0;x<width;x++) {
                int dx=left+x;
                if (dx<0 || dx>=fw) continue;
                int source=(sourceRow+x)*4, target=(targetRow+dx)*4;
                double a=pixels[source+3]/255.0*opacity;
                if (a<=0.002) continue;
                double inverse=1-a;
                rgba[target]=(byte)(pixels[source+2]*a+rgba[target]*inverse+0.5);
                rgba[target+1]=(byte)(pixels[source+1]*a+rgba[target+1]*inverse+0.5);
                rgba[target+2]=(byte)(pixels[source]*a+rgba[target+2]*inverse+0.5);
                rgba[target+3]=255;
            }
        }
    }

    // 贴进屏幕预览层（透明累积、BGRA，与 LayerPixel 同一套口径）。
    public void BlendLayer(byte[] buf, int fw, int fh, int left, int top, double opacity) {
        if (pixels==null || opacity<=0) return;
        if (opacity>1) opacity=1;
        for (int y=0;y<height;y++) {
            int dy=top+y;
            if (dy<0 || dy>=fh) continue;
            int sourceRow=y*width, targetRow=dy*fw;
            for (int x=0;x<width;x++) {
                int dx=left+x;
                if (dx<0 || dx>=fw) continue;
                int source=(sourceRow+x)*4, target=(targetRow+dx)*4;
                double a=pixels[source+3]/255.0*opacity;
                if (a<=0.002) continue;
                double inverse=1-a;
                buf[target]=(byte)(pixels[source+2]*a+buf[target]*inverse);
                buf[target+1]=(byte)(pixels[source+1]*a+buf[target+1]*inverse);
                buf[target+2]=(byte)(pixels[source]*a+buf[target+2]*inverse);
                buf[target+3]=(byte)(255.0*a+buf[target+3]*inverse);
            }
        }
    }
}

// 自绘指针：这台机器上让 WGC 自己捕获指针，屏幕上会同时出现硬件光标和合成光标两层
// （合成那层还会慢半拍、随形状变），录到的帧里也带着它。所以录制改成「采集不含指针 +
// 每帧按 GetCursorInfo 的实时位置与形状自己画一个」：屏幕只剩系统那一个，GIF 里仍有鼠标。
// 只用 GDI 读光标位图与热点，不 hook、不注入输入、不改系统指针设置。
class CursorPainter {
    const int CURSOR_SHOWING = 1;
    const int DIB_RGB_COLORS = 0;
    const int BI_RGB = 0;
    const int DI_NORMAL = 3;
    const int MAX_CURSOR_EDGE = 256;
    const int VK_LBUTTON = 0x01;
    const int VK_RBUTTON = 0x02;
    const int VK_MBUTTON = 0x04;
    // 淡墨笔迹：寿命 340ms，最宽 3.55px（半径 1.775）。宽度与浓度都按 age 归一收，
    // 尾端保留 47% 宽、浓度归零，像一笔淡墨慢慢淡掉。
    const double TRAIL_LIFE_MS = 340;
    const double TRAIL_RADIUS = 1.775;
    const double TRAIL_WIDTH_MIN = 0.47;   // 尾端最窄保留 47%
    const double TRAIL_ALPHA_MAX = 0.89;
    // 轨迹头部补点：只画采样点的话，头会明显落在指针后面，看着就是慢半拍。
    // 距离太远（甩鼠标、切窗口）就不补，宁愿断开也不要拉一条长直线。
    // 与 renderer/cursor-effects.mjs 的 HEAD_GAP_MAX 对齐。
    const double TRAIL_HEAD_GAP_MIN = 0.8;
    const double TRAIL_HEAD_MAX = 220;
    const int TRAIL_SUBDIVIDE = 6;    // 一段贝塞尔切几刀：采样已经 8ms 一个点，六刀就到 1 像素一级
    // 按下脉冲：520ms 内从指针位置爆开一圈小粒子（左青绿、右橙、中键米白）。
    const double PULSE_LIFE_MS = 620;
    const int PARTICLE_COUNT = 10;
    const double PARTICLE_SPREAD = 44;
    // 滚轮箭头：跟光带同一支青绿、圆头。存在感靠四样：尺寸比光带粗一档并先大 35% 再 130ms 弹回、
    // 沿滚动方向冲出去 12px、青绿外面压一圈深墨绿边（浅底看深边、深底看青绿）、
    // 只要还在接着滚就一直满亮（合并窗口 400ms）。指针右上方 15/-17 是给它腾的位置。
    // 参数与 renderer/cursor-effects.mjs 对齐。
    const double ARROW_LIFE_MS = 620;
    const double ARROW_MERGE_MS = 400;
    const double ARROW_DX = 15;
    const double ARROW_DY = -17;
    const double ARROW_LINE = 3.2;
    // V 形的张角：两翼水平展开的倍数（相对臂长）。1.20 约 85°，接近直角翼。
    const double ARROW_WING = 1.20;
    const double ARROW_POP = 12;
    const double ARROW_POP_MS = 140;
    const double ARROW_SNAP_MS = 200;
    const double ARROW_SNAP = 0.42;
    const double ARROW_BEAT_MS = 200;
    const double WHEEL_DELTA = 120;
    // 按键标签：按住期间一直亮，松手后 600ms 淡出；位置钉在按下那一拍的指针处（不跟着手跑）。
    const double KEY_HOLD_MS = 600;
    const double KEY_FADE_MS = 220;
    const int KEY_DX = 18, KEY_DY = 20;
    static readonly Stopwatch Clock = Stopwatch.StartNew();
    // Kind：-1 空手，0 左键，1 右键，2 中键（与 Pulse.Kind 同一套编号）。
    // 每个点记住它生成时按住哪个键，画的时候按段取色，颜色的切换就落在按键发生的位置。
    struct Sample { public double X, Y, T; public int Kind; }
    struct Pulse { public double X, Y, T; public int Kind; public int Seed; }
    // Axis 0=纵向 1=横向；Dir 正=向上/向右。Steps 是滚了几格（合并同方向的连续滚动）。
    // T 跟着每次滚动往后走（所以一直在滚就一直亮），Born 固定在第一次出现那一刻（只管尺寸回弹与张开）。
    class Arrow { public double X, Y, T, Born; public int Axis; public int Dir; public int Steps; }

    [StructLayout(LayoutKind.Sequential)] struct CursorInfo { public int Size; public int Flags; public IntPtr Handle; public Point Position; }
    [StructLayout(LayoutKind.Sequential)] struct IconInfo { public int IsIcon; public int HotspotX; public int HotspotY; public IntPtr Mask; public IntPtr Color; }
    [StructLayout(LayoutKind.Sequential)] struct BitmapHeader {
        public int Size, Width, Height; public short Planes, BitCount;
        public int Compression, SizeImage, XPelsPerMeter, YPelsPerMeter, ClrUsed, ClrImportant;
    }
    [StructLayout(LayoutKind.Sequential)] struct BitmapInfo { public BitmapHeader Header; public int Colors; }

    [DllImport("user32.dll")] static extern bool GetCursorInfo(ref CursorInfo info);
    [DllImport("user32.dll")] static extern bool GetCursorPos(out Point point);
    // 物理坐标那一支：只在 PMv2 线程上才拿到与选区同一套物理像素（unaware 线程两处都给逻辑像素）。
    [DllImport("user32.dll")] static extern bool GetPhysicalCursorPos(out Point point);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")] static extern bool GetIconInfo(IntPtr icon, out IconInfo info);
    [DllImport("user32.dll")] static extern short GetAsyncKeyState(int key);
    [DllImport("user32.dll")] static extern bool DrawIconEx(IntPtr dc, int x, int y, IntPtr icon, int width, int height, int step, IntPtr flickerFree, int flags);
    [DllImport("gdi32.dll")] static extern IntPtr CreateCompatibleDC(IntPtr source);
    [DllImport("gdi32.dll")] static extern bool DeleteDC(IntPtr dc);
    [DllImport("gdi32.dll")] static extern bool DeleteObject(IntPtr handle);
    [DllImport("gdi32.dll")] static extern IntPtr SelectObject(IntPtr dc, IntPtr handle);
    [DllImport("gdi32.dll")] static extern IntPtr CreateDIBSection(IntPtr dc, ref BitmapInfo info, uint usage, out IntPtr bits, IntPtr section, uint offset);

    IntPtr dc, dib, previous, bits;
    IntPtr loaded;
    byte[] scratch;         // 读回 DIB 的整幅缓存
    byte[] pixels;          // 光标实际画到的包围盒，BGRA
    int width, height, hotspotX, hotspotY;
    bool visible;
    Point position;
    readonly List<Sample> trail = new List<Sample>();
    readonly List<Pulse> pulses = new List<Pulse>();
    readonly List<Arrow> arrows = new List<Arrow>();
    long wheelBaseV, wheelBaseH;        // 上一帧读到的滚轮累计值；两次之差就是这段滚了多少
    bool wheelPrimed;
    bool leftDown, rightDown, middleDown;
    double lastTrackMs;
    bool animating;
    // 按键标签：text 空 = 不显示；keyUntil 到点后 KEY_FADE_MS 内淡出。
    string keyText = "";       // 空串表示当前没有标签（只当开关用，内容在 keyLabel 里）
    double keyX, keyY, keyUntil;
    long keySeq = -1;
    readonly KeyLabel keyLabel = new KeyLabel();
    OverlayWindow overlay;
    byte[] coverage;                       // 一笔画在这一帧的覆盖度（取最大值，不叠深）
    readonly List<int> touched = new List<int>();

    // 采样线程：GIF 录制取帧只有 10Hz，采样跟着它太稀（340ms 窗口里只剩三个点，曲线全靠插值猜）。
    // 独立线程每 8ms 读一次光标位置，绘制时拿快照，轨迹才贴真实路径；帧率与编码负载不动。
    readonly object trailLock = new object();
    Thread sampler;
    volatile bool samplerStop;

    // 轨迹或脉冲还没满寿：主循环据此继续补帧，否则桌面静止时动画会卡在最后一帧。
    public bool Animating { get { return animating; } }

    public CursorPainter() {
        position=new Point();
        // 滚轮钩子随录制启用；挂不上只是少一个效果，不影响位置与点击。
        WheelFeed.Start();
        // 键盘钩子同理：挂不上就只是没有按键标签。
        KeyFeed.Start();
        dc=CreateCompatibleDC(IntPtr.Zero);
        if (dc==IntPtr.Zero) return;
        var info=new BitmapInfo { Header=new BitmapHeader {
            Size=Marshal.SizeOf(typeof(BitmapHeader)), Width=MAX_CURSOR_EDGE, Height=-MAX_CURSOR_EDGE,
            Planes=1, BitCount=32, Compression=BI_RGB } };
        dib=CreateDIBSection(dc,ref info,DIB_RGB_COLORS,out bits,IntPtr.Zero,0);
        if (dib==IntPtr.Zero) { bits=IntPtr.Zero; return; }
        previous=SelectObject(dc,dib);
        StartSampler();
    }

    // 采样线程：只读光标位置，不碰画面、不写盘。轨迹点由它按 8ms 一记，
    // 主线程只负责取快照画图；两边共用 trailLock。
    void StartSampler() {
        if (sampler!=null) return;
        samplerStop=false;
        sampler=new Thread(SampleLoop);
        sampler.IsBackground=true;
        sampler.Start();
    }
    void SampleLoop() {
        // 采样线程自己没设过 DPI 感知，默认按进程（unaware）把指针坐标折成逻辑像素；
        // 主线程 Track 用的是 PMv2 物理像素。两套坐标混进同一条轨迹，光带就退化成一笔
        // 固定的斜线（200% 缩放下是斜向内收的一半位置）。先对齐主线程的 PMv2，再只读物理坐标。
        // 设置失败时只用主线程的物理采样，不把不同坐标混进轨迹。
        if (SetThreadDpiAwarenessContext(new IntPtr(-4))==IntPtr.Zero) return;
        while (!samplerStop) {
            try {
                Point p;
                if (GetPhysicalCursorPos(out p)) {
                    double now=Clock.Elapsed.TotalMilliseconds;
                    int kind=ActiveKind();
                    lock (trailLock) {
                        int count=trail.Count;
                        Sample last=count==0 ? new Sample() : trail[count-1];
                        double dx=p.X-last.X, dy=p.Y-last.Y;
                        if (count==0 || dx*dx+dy*dy>=1.2) trail.Add(new Sample { X=p.X, Y=p.Y, T=now, Kind=kind });
                        // 顺手清掉早就过期的点；窗口比绘制窗口宽一点，不抢主线程正要用的。
                        int keep=0;
                        for (int i=0;i<trail.Count;i++) if (now-trail[i].T<=TRAIL_LIFE_MS+400) { trail[keep++]=trail[i]; }
                        if (keep!=trail.Count) trail.RemoveRange(keep,trail.Count-keep);
                    }
                }
            } catch { /* 采样失败不打断录制。 */ }
            Thread.Sleep(8);
        }
    }

    // 读一次当前指针状态；返回 true 表示画面得重画（位置、形状、可见性、轨迹或脉冲变化）。
    public bool Track() {
        if (dc==IntPtr.Zero) { visible=false; return false; }
        var info=new CursorInfo { Size=Marshal.SizeOf(typeof(CursorInfo)) };
        if (!GetCursorInfo(ref info)) { visible=false; return false; }
        double now=Clock.Elapsed.TotalMilliseconds;
        lastTrackMs=now;
        bool showing=info.Handle!=IntPtr.Zero && (info.Flags & CURSOR_SHOWING)!=0;
        // 位置单独向 GetPhysicalCursorPos 要：输入框、编辑器里会换成自绘的 I 形光标，系统光标被藏起来，
        // CURSORINFO.Position 就停在隐藏前的旧位置，轨迹会错位。采样线程用同一支读法，
        // 两处坐标才在同一条轨迹上；取不到再退 GetCursorPos，最后才是 CURSORINFO 的位置。
        Point actual;
        if (!GetPhysicalCursorPos(out actual) && !GetCursorPos(out actual)) actual=info.Position;
        bool changed=showing!=visible || actual.X!=position.X || actual.Y!=position.Y;
        visible=showing;
        position=actual;
        if (showing) {
            if (info.Handle!=loaded) {
                loaded=info.Handle;
                Load(info.Handle);
                // 这一次没读出位图（例如光标正好在切形状）：不缓存句柄，下一帧再试。
                if (pixels==null) loaded=IntPtr.Zero;
                changed=true;
            }
        }
        // 采样不看 showing：光标藏起来时位置照样在变，轨迹得跟得上。
        // 采样线程已经按 8ms 一记，这里只补它没盖住的那一拍（去重条件一样）。
        lock (trailLock) {
            bool first=trail.Count==0;
            Sample last=first ? new Sample() : trail[trail.Count-1];
            double dx=position.X-last.X, dy=position.Y-last.Y;
            if (first || dx*dx+dy*dy>=1.2) {
                trail.Add(new Sample { X=position.X, Y=position.Y, T=now, Kind=ActiveKind() });
                changed=true;
            }
        }
        // 按下沿：每帧读一次三个键的状态，只认 0→按下 那一拍；不落日志、不看内容。
        if (TrackButton(VK_LBUTTON,ref leftDown,0,now)) changed=true;
        if (TrackButton(VK_RBUTTON,ref rightDown,1,now)) changed=true;
        if (TrackButton(VK_MBUTTON,ref middleDown,2,now)) changed=true;
        // 滚轮：钩子给的是单调累计值，两次读之差就是这段滚了多少（一格 120）。
        long wheelV=WheelFeed.Vertical, wheelH=WheelFeed.Horizontal;
        if (!wheelPrimed) { wheelBaseV=wheelV; wheelBaseH=wheelH; wheelPrimed=true; }
        else {
            long deltaV=wheelV-wheelBaseV, deltaH=wheelH-wheelBaseH;
            wheelBaseV=wheelV; wheelBaseH=wheelH;
            if (deltaV!=0) {  AddArrow(0,deltaV>0?1:-1,deltaV,now); changed=true; }
            if (deltaH!=0) { AddArrow(1,deltaH>0?1:-1,deltaH,now); changed=true; }
        }
        // 按键：序号变了才算换了一组键，换组时把标签挪到当前指针处。
        long keySerial;
        string heldKeys=KeyFeed.Snapshot(out keySerial);
        if (keySerial!=keySeq) {
            keySeq=keySerial;
            var caps=KeyText.Caps(heldKeys);
            if (caps.Count!=0) {
                keyText="on";
                keyX=position.X;
                keyY=position.Y;
                keyLabel.Set(caps);
            }
            changed=true;
        }
        if (keyText.Length!=0) {
            // 还按着就一直续命；松手后靠 keyUntil 到点。
            if (heldKeys!="-") keyUntil=now+KEY_HOLD_MS;
            if (now>keyUntil+KEY_FADE_MS) { keyText=""; keyLabel.Clear(); }
            changed=true;      // 淡出那段也得一帧帧出，否则会卡在半透明
        }
        // 过期清理：最后一批点/脉冲消失那一拍也要报变化，好发一帧干净的收尾。
        lock (trailLock) {
            int trailKeep=0;
            for (int i=0;i<trail.Count;i++) if (now-trail[i].T<=TRAIL_LIFE_MS) { trail[trailKeep++]=trail[i]; }
            if (trailKeep!=trail.Count) { trail.RemoveRange(trailKeep,trail.Count-trailKeep); changed=true; }
        }
        int keep=0;
        for (int i=0;i<pulses.Count;i++) if (now-pulses[i].T<=PULSE_LIFE_MS) { pulses[keep++]=pulses[i]; }
        if (keep!=pulses.Count) { pulses.RemoveRange(keep,pulses.Count-keep); changed=true; }
        keep=0;
        for (int i=0;i<arrows.Count;i++) if (now-arrows[i].T<=ARROW_LIFE_MS) { arrows[keep++]=arrows[i]; }
        if (keep!=arrows.Count) { arrows.RemoveRange(keep,arrows.Count-keep); changed=true; }
        lock (trailLock) { animating=trail.Count>0 || pulses.Count>0 || arrows.Count>0 || keyText.Length!=0; }
        return changed;
    }

    // 一次滚动量进来：同方向、接得紧（280ms 内）就并成一支，不刷一排箭头。
    void AddArrow(int axis, int dir, long delta, double now) {
        int steps=(int)Math.Max(1,Math.Min(6,Math.Abs(delta)/WHEEL_DELTA));
        if (arrows.Count>0) {
            Arrow tail=arrows[arrows.Count-1];
            if (tail.Axis==axis && tail.Dir==dir && now-tail.T<ARROW_MERGE_MS) {
                tail.Steps=Math.Min(6,tail.Steps+steps);
                tail.T=now;
                return;
            }
        }
        arrows.Add(new Arrow { X=position.X, Y=position.Y, T=now, Born=now, Axis=axis, Dir=dir, Steps=steps });
    }

    bool TrackButton(int key, ref bool down, int kind, double now) {
        bool pressed=(GetAsyncKeyState(key) & 0x8000)!=0;
        if (!pressed) {
            // 松开也要补一个点，颜色从松手那一拍切回去。
            if (down) { down=false; AddTrailMark(now); return true; }
            return false;
        }
        if (down) return false;
        down=true;
        AddTrailMark(now);
        pulses.Add(new Pulse { X=position.X, Y=position.Y, T=now, Kind=kind,
            Seed=(int)((position.X*73856093) ^ (position.Y*19349663) ^ (long)now) });
        return true;
    }

    // 当前按住哪个键：-1 空手，0 左，1 右，2 中。左右同时按算左（左手主操作）。
    int ActiveKind() {
        if (leftDown) return 0;
        if (rightDown) return 1;
        if (middleDown) return 2;
        return -1;
    }

    // 按下/松开那一拍补一个点：不带它的话，快拖时颜色要等到下一次采样才切，前面会留一截旧色。
    // 光标藏着时位置也在变，照样补点，颜色切换才落得准。
    void AddTrailMark(double now) {
        int kind=ActiveKind();
        lock (trailLock) {
            if (trail.Count>0 && trail[trail.Count-1].Kind==kind) return;
            trail.Add(new Sample { X=position.X, Y=position.Y, T=now, Kind=kind });
        }
    }

    // 固定种子的伪随机：同一个脉冲每帧算出同一批粒子，不会逐帧跳。
    static double Rand(int seed, int index) {
        uint h=(uint)(seed*374761393)+(uint)(index*668265263);
        h=(h ^ (h >> 13))*1274126177u;
        h ^= h >> 16;
        return (h & 0xFFFF)/65535.0;
    }

    // 视频沿用录制页的特效，只把系统指针画进底帧。
    public void ComposePointer(byte[] rgba, int frameWidth, int frameHeight, int originX, int originY) {
        if (rgba!=null && visible && pixels!=null) DrawCursor(rgba,frameWidth,frameHeight,originX,originY);
    }

    // 把叠加层（光带 → 按下脉冲 → 头光 → 指针 → 按键标签）合成进一帧 RGBA，越界部分直接裁掉。
    public void Compose(byte[] rgba, int frameWidth, int frameHeight, int originX, int originY) {
        if (rgba==null) return;
        double now=lastTrackMs;
        DrawArrows(rgba,frameWidth,frameHeight,originX,originY,now);
        DrawTrail(rgba,frameWidth,frameHeight,originX,originY,now);
        DrawPulses(rgba,frameWidth,frameHeight,originX,originY,now);
        if (visible && pixels!=null) {
            DrawGlow(rgba,frameWidth,frameHeight,position.X-originX,position.Y-originY);
            DrawCursor(rgba,frameWidth,frameHeight,originX,originY);
        }
        // 标签在最上层：指针不可见（比如手移出选区）时也照样看得见刚按了什么。
        DrawKeyLabel(rgba,frameWidth,frameHeight,originX,originY,now);
    }

    // 标签该落在哪：先试右下，放不下就翻到左侧/上方，总在画布里面。
    bool TryLabelBox(int fw, int fh, int ox, int oy, double now, out int left, out int top, out double fade) {
        left=0; top=0; fade=0;
        // 录制面积变了就按新短边重算胶带尺寸（换选区/换窗口时）。
        keyLabel.UseFrame(fw, fh);
        if (!keyLabel.HasText) return false;
        double life=now-keyUntil;
        if (life>KEY_FADE_MS) return false;
        fade=life<=0 ? 1 : 1-life/KEY_FADE_MS;
        int originLeft=(int)Math.Round(keyX-ox), originTop=(int)Math.Round(keyY-oy);
        // 位图四周有投影余地，定位时减回去，胶带本体才是从右下 18/20 开始。
        int margin=keyLabel.Margin;
        int offX=(int)Math.Round(keyLabel.CapHeight*0.6), offY=(int)Math.Round(keyLabel.CapHeight*0.66);   // 与 renderer 的 0.6/0.66 倍对齐
        left=originLeft+offX-margin;
        top=originTop+offY-margin;
        if (left+keyLabel.Width>fw-4) left=originLeft-offX-keyLabel.Width+margin;
        if (top+keyLabel.Height>fh-4) top=originTop-offY-keyLabel.Height+margin;
        // 指针贴着画面边时翻一次也未必放得下，最后再夹回画面里，不然直接跑出帧外看不见。
        if (left<4) left=4;
        if (top<4) top=4;
        if (left+keyLabel.Width>fw-4) left=Math.Max(4, fw-4-keyLabel.Width);
        if (top+keyLabel.Height>fh-4) top=Math.Max(4, fh-4-keyLabel.Height);
        return true;
    }

    void DrawKeyLabel(byte[] rgba, int fw, int fh, int ox, int oy, double now) {
        int left, top; double fade;
        if (!TryLabelBox(fw,fh,ox,oy,now,out left,out top,out fade)) return;
        keyLabel.BlendInto(rgba,fw,fh,left,top,fade);
    }

    void DrawKeyLabelLayer(byte[] buf, int fw, int fh, int ox, int oy, double now) {
        int left, top; double fade;
        if (!TryLabelBox(fw,fh,ox,oy,now,out left,out top,out fade)) return;
        keyLabel.BlendLayer(buf,fw,fh,left,top,fade);
    }

    // 指针本体：以热点对齐，越界部分直接裁掉。
    void DrawCursor(byte[] rgba, int frameWidth, int frameHeight, int originX, int originY) {
        int left=position.X-hotspotX-originX, top=position.Y-hotspotY-originY;
        if (left>=frameWidth || top>=frameHeight || left+width<=0 || top+height<=0) return;
        for (int y=0;y<height;y++) {
            int dy=top+y;
            if (dy<0 || dy>=frameHeight) continue;
            int sourceRow=y*width, targetRow=dy*frameWidth;
            for (int x=0;x<width;x++) {
                int dx=left+x;
                if (dx<0 || dx>=frameWidth) continue;
                int source=(sourceRow+x)*4, target=(targetRow+dx)*4;
                int alpha=pixels[source+3];
                if (alpha==0) continue;
                if (alpha==255) {
                    rgba[target]=pixels[source+2]; rgba[target+1]=pixels[source+1]; rgba[target+2]=pixels[source];
                } else {
                    int inverse=255-alpha;
                    rgba[target]=(byte)((pixels[source+2]*alpha+rgba[target]*inverse+127)/255);
                    rgba[target+1]=(byte)((pixels[source+1]*alpha+rgba[target+1]*inverse+127)/255);
                    rgba[target+2]=(byte)((pixels[source]*alpha+rgba[target+2]*inverse+127)/255);
                }
                rgba[target+3]=255;
            }
        }
    }

    // 箭头几何：V 形的中心、方向、臂长与淡出系数。GIF 帧与屏幕预览共用这一份，形状不会两样。
    // 臂长与方向位移都按 Born 算（只管出现那一下）；淡出按 T 算（还在接着滚就一直满亮）。
    static bool ArrowGeometry(Arrow a, int ox, int oy, double now,
            out double cx, out double cy, out double ux, out double uy, out double arm, out double fade) {
        cx=0; cy=0; ux=0; uy=0; arm=0; fade=0;
        double age=(now-a.T)/ARROW_LIFE_MS;
        if (age<0 || age>=1) return false;
        fade=age < 0.55 ? 1 : Math.Pow(1-(age-0.55)/0.45,1.8);
        double born=now-a.Born;
        double grown=Math.Min(1.0,born/110);
        double snap=Math.Max(0.0,1-born/ARROW_SNAP_MS);
        arm=(7.2+Math.Min(a.Steps,4)*1.1)*(0.8+0.2*grown)*(1+ARROW_SNAP*snap*snap);
        double pop=1-Math.Pow(1-Math.Min(1.0,born/ARROW_POP_MS),3);
        double drift=ARROW_POP*pop*a.Dir;
        cx=a.X-ox+ARROW_DX+(a.Axis==1?drift:0);
        cy=a.Y-oy+ARROW_DY-(a.Axis==0?drift:0);
        if (a.Axis==0) uy=(a.Dir>0 ? -1 : 1); else ux=(a.Dir>0 ? 1 : -1);
        return true;
    }

    // 闪烁：200ms 一个周期，亮 100ms 暗 100ms。GIF 是 10FPS，帧间隔 100ms
    // 正好半个周期，录出来就是稳定的“隔帧亮一次”。
    static double Beat(Arrow a, double now) {
        double value=Math.Sin((now-a.Born)/ARROW_BEAT_MS*Math.PI*2);
        return value<0 ? 0 : value;
    }

    // 给中心、方向、臂长，算出 V 形三个点。
    static void Chevron(double cx, double cy, double ux, double uy, double arm,
            out double tipX, out double tipY, out double w1x, out double w1y, out double w2x, out double w2y) {
        double px=-uy, py=ux;
        tipX=cx+ux*arm; tipY=cy+uy*arm;
        double baseX=cx-ux*arm*0.30, baseY=cy-uy*arm*0.30;
        w1x=baseX+px*arm*ARROW_WING; w1y=baseY+py*arm*ARROW_WING;
        w2x=baseX-px*arm*ARROW_WING; w2y=baseY-py*arm*ARROW_WING;
    }

    // 滚轮箭头：从后往前依次拖影、外光、深墨绿描边、青绿主线。
    // 抓眼的是尺寸回弹与沿方向的位移；描边是为了浅色底上也能把轮廓拉开。
    void DrawArrows(byte[] rgba, int fw, int fh, int ox, int oy, double now) {
        if (arrows.Count==0) return;
        int size=fw*fh;
        if (coverage==null || coverage.Length!=size) coverage=new byte[size];
        for (int i=0;i<arrows.Count;i++) {
            double cx, cy, ux, uy, arm, fade;
            if (!ArrowGeometry(arrows[i],ox,oy,now,out cx,out cy,out ux,out uy,out arm,out fade)) continue;
            double beat=Beat(arrows[i],now);
            arm*=(1+0.08*beat);
            int mr=(int)Math.Round(95+119*beat), mg=(int)Math.Round(174+81*beat), mb=(int)Math.Round(134+100*beat);
            double tipX, tipY, w1x, w1y, w2x, w2y;
            // 拖影：落后一截、小一号、淡，滚得快时像被拉出一道残影。
            Chevron(cx-ux*arm*0.85,cy-uy*arm*0.85,ux,uy,arm*0.60,out tipX,out tipY,out w1x,out w1y,out w2x,out w2y);
            double ghost=ARROW_LINE*0.35;
            PlotCapsule(fw,fh,tipX,tipY,w1x,w1y,ghost,ghost);
            PlotCapsule(fw,fh,tipX,tipY,w2x,w2y,ghost,ghost);
            FlushCoverage(rgba,fw,95,174,134,0.26*fade);
            // 外光：闪的时候跟着涨一圈
            Chevron(cx,cy,ux,uy,arm,out tipX,out tipY,out w1x,out w1y,out w2x,out w2y);
            double wide=ARROW_LINE*0.5+1.6+3.5*beat*0.5, thin=ARROW_LINE*0.5, edge=ARROW_LINE*0.5+1.1;
            PlotCapsule(fw,fh,tipX,tipY,w1x,w1y,wide,wide);
            PlotCapsule(fw,fh,tipX,tipY,w2x,w2y,wide,wide);
            FlushCoverage(rgba,fw,95,174,134,(0.22+0.34*beat)*fade);
            // 深墨绿描边
            PlotCapsule(fw,fh,tipX,tipY,w1x,w1y,edge,edge);
            PlotCapsule(fw,fh,tipX,tipY,w2x,w2y,edge,edge);
            FlushCoverage(rgba,fw,12,74,58,0.46*fade);
            // 主线：颜色跟着闪
            PlotCapsule(fw,fh,tipX,tipY,w1x,w1y,thin,thin);
            PlotCapsule(fw,fh,tipX,tipY,w2x,w2y,thin,thin);
            FlushCoverage(rgba,fw,mr,mg,mb,0.96*fade);
        }
    }

    void DrawArrowsLayer(byte[] buf, int fw, int fh, int ox, int oy, double now) {
        for (int i=0;i<arrows.Count;i++) {
            double cx, cy, ux, uy, arm, fade;
            if (!ArrowGeometry(arrows[i],ox,oy,now,out cx,out cy,out ux,out uy,out arm,out fade)) continue;
            double beat=Beat(arrows[i],now);
            arm*=(1+0.08*beat);
            int mr=(int)Math.Round(95+119*beat), mg=(int)Math.Round(174+81*beat), mb=(int)Math.Round(134+100*beat);
            double tipX, tipY, w1x, w1y, w2x, w2y;
            Chevron(cx-ux*arm*0.85,cy-uy*arm*0.85,ux,uy,arm*0.60,out tipX,out tipY,out w1x,out w1y,out w2x,out w2y);
            double ghost=ARROW_LINE*0.35;
            LayerCapsule(buf,fw,fh,tipX,tipY,w1x,w1y,ghost,ghost,95,174,134,0.26*fade);
            LayerCapsule(buf,fw,fh,tipX,tipY,w2x,w2y,ghost,ghost,95,174,134,0.26*fade);
            Chevron(cx,cy,ux,uy,arm,out tipX,out tipY,out w1x,out w1y,out w2x,out w2y);
            double wide=ARROW_LINE*0.5+1.6+3.5*beat*0.5, thin=ARROW_LINE*0.5, edge=ARROW_LINE*0.5+1.1;
            LayerCapsule(buf,fw,fh,tipX,tipY,w1x,w1y,wide,wide,95,174,134,(0.22+0.34*beat)*fade);
            LayerCapsule(buf,fw,fh,tipX,tipY,w2x,w2y,wide,wide,95,174,134,(0.22+0.34*beat)*fade);
            LayerCapsule(buf,fw,fh,tipX,tipY,w1x,w1y,edge,edge,12,74,58,0.46*fade);
            LayerCapsule(buf,fw,fh,tipX,tipY,w2x,w2y,edge,edge,12,74,58,0.46*fade);
            LayerCapsule(buf,fw,fh,tipX,tipY,w1x,w1y,thin,thin,mr,mg,mb,0.96*fade);
            LayerCapsule(buf,fw,fh,tipX,tipY,w2x,w2y,thin,thin,mr,mg,mb,0.96*fade);
        }
    }

    // 淡墨笔迹：中心线用中点二次贝塞尔细分；覆盖度取最大值（一笔自叠不发黑），
    // 宽度与浓度都按 age 归一收，最后一对画到真实末点。
    // 一段轨迹一个颜色，所以按「按住哪个键」分遍画：同一颜色的段攒进同一张覆盖度，一遍刷一个色。
    // 四遍最多把点集扫四回，轨迹点本来就少，GIF 与屏幕叠加层都扛得住。
    void DrawTrail(byte[] rgba, int fw, int fh, int ox, int oy, double now) {
        DrawTrailInto(rgba,fw,fh,ox,oy,now,false);
    }

    void DrawTrailInto(byte[] target, int fw, int fh, int ox, int oy, double now, bool layer) {
        // 采样线程可能在加新点：先拿一份快照，后面的下标就不会被中途挤走。
        Sample[] snapshot;
        lock (trailLock) { snapshot=trail.ToArray(); }
        int count=snapshot.Length;
        if (count<2) return;
        int size=fw*fh;
        if (coverage==null || coverage.Length!=size) coverage=new byte[size];
        // 尾端按时间窗口插值：起点每帧连续后退，不跟着采样点一格一格跳。
        // 录制时取帧是 10Hz，不插值的话尾巴每 100ms 会突然缩掉一整段。
        double from=now-TRAIL_LIFE_MS;
        int startIdx=-1;
        for (int i=0;i<count;i++) { if (snapshot[i].T>=from) { startIdx=i; break; } }
        if (startIdx<0) return;
        Sample startSample;
        if (startIdx>0 && snapshot[startIdx].T>from) {
            Sample a=snapshot[startIdx-1], b=snapshot[startIdx];
            double span=b.T-a.T;
            double k=span>0 ? (from-a.T)/span : 1;
            if (k<0) k=0; else if (k>1) k=1;
            startSample=new Sample { X=a.X+(b.X-a.X)*k, Y=a.Y+(b.Y-a.Y)*k, T=from, Kind=a.Kind };
        } else startSample=snapshot[startIdx];
        // 头部补一个「当前指针」点，轨迹才贴手。
        bool head=false;
        if (visible) {
            Sample last=snapshot[count-1];
            double gapX=position.X-last.X, gapY=position.Y-last.Y;
            double gap=Math.Sqrt(gapX*gapX+gapY*gapY);
            if (gap>TRAIL_HEAD_GAP_MIN && gap<TRAIL_HEAD_MAX) head=true;
        }
        int body=count-startIdx;
        int n=1+body+(head?1:0);
        if (n<2) return;
        var pts=new Sample[n];
        pts[0]=startSample;
        for (int i=0;i<body;i++) pts[1+i]=snapshot[startIdx+i];
        if (head) pts[n-1]=new Sample { X=position.X, Y=position.Y, T=now, Kind=ActiveKind() };
        // 时间插值改到 pts 上算：补的那个点是临时的，不在 trail 里。
        Func<double,double> timeAt=index => {
            if (n<2) return pts[0].T;
            int i=(int)Math.Floor(index);
            if (i<0) i=0;
            if (i>n-1) i=n-1;
            if (i>=n-1) return pts[n-1].T;
            return pts[i].T+(pts[i+1].T-pts[i].T)*(index-i);
        };
        // pass 就是 Sample.Kind：先空手（-1），再左（0）、右（1）、中（2）。
        for (int pass=-1;pass<3;pass++) {
            bool drew=false;
            double startX=pts[0].X, startY=pts[0].Y;
            for (int i=0;i<n-1;i++) {
                // 最后一对的终点用真实末点，不只画到中点：否则轨迹尖总差半截。
                double endX=(i==n-2) ? pts[n-1].X : (pts[i].X+pts[i+1].X)*0.5;
                double endY=(i==n-2) ? pts[n-1].Y : (pts[i].Y+pts[i+1].Y)*0.5;
                // 不属于这一遍的段也要把贝塞尔起点推过去，否则后面的段会接错地方。
                if (pts[i].Kind!=pass) { startX=endX; startY=endY; continue; }
                double controlX=pts[i].X, controlY=pts[i].Y;
                for (int k=0;k<TRAIL_SUBDIVIDE;k++) {
                    double t0=k/(double)TRAIL_SUBDIVIDE, t1=(k+1)/(double)TRAIL_SUBDIVIDE;
                    double age0=now-timeAt(i+t0), age1=now-timeAt(i+t1);
                    double r0=TRAIL_RADIUS*InkWidth(age0), r1=TRAIL_RADIUS*InkWidth(age1);
                    if (r0<=0.05 && r1<=0.05) continue;
                    double a0=InkAlpha(age0), a1=InkAlpha(age1);
                    double x0=Quad(startX,controlX,endX,t0)-ox, y0=Quad(startY,controlY,endY,t0)-oy;
                    double x1=Quad(startX,controlX,endX,t1)-ox, y1=Quad(startY,controlY,endY,t1)-oy;
                    PlotCapsule(fw,fh,x0,y0,x1,y1,r0,r1,a0,a1);
                    drew=true;
                }
                startX=endX; startY=endY;
            }
            if (!drew) continue;
            int cr,cg,cb;
            TrailColour(pass,out cr,out cg,out cb);
            if (layer) FlushCoverageLayer(target,fw,cr,cg,cb,1.0);
            else FlushCoverage(target,fw,cr,cg,cb,1.0);
        }
    }

    // 轨迹配色：空手 -1 是淡墨青绿；0/1/2 对应左/右/中。
    // 中键的米白在浅底上确实偏弱（中键拖动少见），宁可弱一点，也不额外再养一个色系。
    static void TrailColour(int kind, out int cr, out int cg, out int cb) {
        if (kind==0) { cr=145; cg=116; cb=199; return; }
        if (kind==1) { cr=199; cg=103; cb=85; return; }
        if (kind==2) { cr=237; cg=233; cb=220; return; }
        cr=83; cg=155; cb=127;
    }

    // 宽度系数：age 归一后 left=1-age/340，尾端保留 47%，前半段几乎不减。
    static double InkWidth(double ageMs) {
        double left=1-ageMs/TRAIL_LIFE_MS;
        if (left<0) left=0; else if (left>1) left=1;
        return TRAIL_WIDTH_MIN+(1-TRAIL_WIDTH_MIN)*Math.Pow(left,0.7);
    }
    // 浓度：同样按 left 走，1.25 次方让尾端更快淡掉。
    static double InkAlpha(double ageMs) {
        double left=1-ageMs/TRAIL_LIFE_MS;
        if (left<0) left=0; else if (left>1) left=1;
        return TRAIL_ALPHA_MAX*Math.Pow(left,1.25);
    }

    // 写覆盖度：内圈实心、外沿 1 像素线性抗锯齿，半径很小时整体变淡（细线不发虚）。
    // alpha0/alpha1 是两端的浓度（按投影 t 插值），默认 1：箭头那几处调用不受影响；
    // 轨迹用它把「尾端淡掉」直接写进覆盖度，flush 时 opacity 给 1。
    void PlotCapsule(int fw, int fh, double x0, double y0, double x1, double y1, double r0, double r1, double alpha0=1, double alpha1=1) {
        double rmax=Math.Max(r0,r1);
        if (rmax<=0) return;
        int minX=(int)Math.Floor(Math.Min(x0,x1)-rmax-0.5), maxX=(int)Math.Ceiling(Math.Max(x0,x1)+rmax+0.5);
        int minY=(int)Math.Floor(Math.Min(y0,y1)-rmax-0.5), maxY=(int)Math.Ceiling(Math.Max(y0,y1)+rmax+0.5);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        double dx=x1-x0, dy=y1-y0, lenSq=dx*dx+dy*dy;
        for (int y=minY;y<=maxY;y++) {
            double py=y+0.5;
            for (int x=minX;x<=maxX;x++) {
                double px=x+0.5, t=1;
                if (lenSq>0.000001) {
                    t=((px-x0)*dx+(py-y0)*dy)/lenSq;
                    if (t<0) t=0; else if (t>1) t=1;
                }
                double radius=r0+(r1-r0)*t;
                double alpha=alpha0+(alpha1-alpha0)*t;
                double ex=px-(x0+dx*t), ey=py-(y0+dy*t);
                double distSq=ex*ex+ey*ey;
                double outer=radius+0.5;
                if (distSq>=outer*outer) continue;
                double cover;
                if (radius>=0.5 && distSq<=(radius-0.5)*(radius-0.5)) cover=1.0;
                else cover=Math.Min(1.0, radius+0.5-Math.Sqrt(distSq))*Math.Min(1.0, radius*2);
                int value=(int)(cover*alpha*255+0.5);
                if (value<=0) continue;
                int index=y*fw+x;
                if (value>coverage[index]) {
                    if (coverage[index]==0) touched.Add(index);
                    coverage[index]=(byte)value;
                }
            }
        }
    }

    void FlushCoverage(byte[] rgba, int fw, int cr, int cg, int cb, double opacity) {
        for (int n=0;n<touched.Count;n++) {
            int index=touched[n];
            double a=coverage[index]/255.0*opacity;
            coverage[index]=0;
            if (a<=0) continue;
            int i=index*4;
            double inv=1-a;
            rgba[i]=(byte)(cr*a+rgba[i]*inv);
            rgba[i+1]=(byte)(cg*a+rgba[i+1]*inv);
            rgba[i+2]=(byte)(cb*a+rgba[i+2]*inv);
            rgba[i+3]=255;
        }
        touched.Clear();
    }

    void FlushCoverageLayer(byte[] buf, int fw, int cr, int cg, int cb, double opacity) {
        for (int n=0;n<touched.Count;n++) {
            int index=touched[n];
            double a=coverage[index]/255.0*opacity;
            coverage[index]=0;
            if (a<=0) continue;
            LayerPixel(buf,fw,index%fw,index/fw,cr,cg,cb,a);
        }
        touched.Clear();
    }

    // 点击烟花：左紫、右朱砂、中米白，与 renderer 的 COLOURS 一致。
    static void PulseColours(int kind, out int cr, out int cg, out int cb, out int lr, out int lg, out int lb) {
        if (kind==1) { cr=217; cg=62; cb=43; lr=255; lg=136; lb=115; return; }
        if (kind==2) { cr=232; cg=228; cb=216; lr=255; lg=255; lb=250; return; }
        cr=139; cg=92; cb=246; lr=199; lg=184; lb=255;
    }

    // 按下：很淡的一圈冲击波 + 一小团化开 + 几颗带短尾的小粒子。宁可少、小、淡，别做成一堆亮点。
    void DrawPulses(byte[] rgba, int fw, int fh, int ox, int oy, double now) {
        for (int i=0;i<pulses.Count;i++) {
            Pulse p=pulses[i];
            double age=(now-p.T)/PULSE_LIFE_MS;
            if (age<0) age=0;
            if (age>=1) continue;
            int cr, cg, cb, lr, lg, lb;
            PulseColours(p.Kind,out cr,out cg,out cb,out lr,out lg,out lb);
            double cx=p.X-ox, cy=p.Y-oy;
            double ease=1-Math.Pow(1-age,4);
            double bloom=age/0.35;
            // 每次点击的起爆团也不一样：大小、浓淡都抽一次。
            double bloomRadius=4.0+Rand(p.Seed,800)*4.5;
            double bloomAlpha=0.26+Rand(p.Seed,801)*0.14;
            if (bloom<1) DrawDisc(rgba,fw,fh,cx,cy,bloomRadius+bloom*8,cr,cg,cb,(1-bloom)*bloomAlpha);
            double fade=Math.Pow(1-age,1.1);
            // 颗数、角度、飞多远、多大，每次点击都重新抽。
            int count=8+(int)(Rand(p.Seed,900)*7);
            for (int k=0;k<count;k++) {
                double angle=2*Math.PI*k/count+(Rand(p.Seed,k)-0.5)*0.9;
                double reach=PARTICLE_SPREAD*(0.32+Rand(p.Seed,k+64)*1.0);
                double dist=reach*ease;
                double cos=Math.Cos(angle), sin=Math.Sin(angle);
                double rr=(1.8+Rand(p.Seed,k+128)*1.6)*(1-age*0.6);
                double alpha=fade*0.95;
                bool light=Rand(p.Seed,k+192)>0.5;
                int pr=light?lr:cr, pg=light?lg:cg, pb=light?lb:cb;
                for (int t=1;t<=2;t++) {
                    double back=dist-t*4.0;
                    if (back<0) break;
                    DrawDisc(rgba,fw,fh,cx+cos*back,cy+sin*back,rr*(1-t*0.26),pr,pg,pb,alpha*(1-t*0.4));
                }
                DrawDisc(rgba,fw,fh,cx+cos*dist,cy+sin*dist,rr,pr,pg,pb,alpha);
            }
        }
    }

    void DrawDisc(byte[] rgba, int fw, int fh, double cx, double cy, double radius, int cr, int cg, int cb, double opacity) {
        if (opacity<=0 || radius<=0) return;
        int minX=(int)Math.Floor(cx-radius-1), maxX=(int)Math.Ceiling(cx+radius+1);
        int minY=(int)Math.Floor(cy-radius-1), maxY=(int)Math.Ceiling(cy+radius+1);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        for (int y=minY;y<=maxY;y++) {
            double dy=y+0.5-cy;
            for (int x=minX;x<=maxX;x++) {
                double dx=x+0.5-cx;
                double cover=radius-Math.Sqrt(dx*dx+dy*dy);
                if (cover<=-1) continue;
                Blend(rgba,fw,x,y,cr,cg,cb,(cover>=0?1:cover+1)*opacity);
            }
        }
    }

    // 很淡的一圈冲击波：只当托底，让烟花的轮廓看得清。
    void DrawRing(byte[] rgba, int fw, int fh, double cx, double cy, double radius, double thickness, int cr, int cg, int cb, double opacity) {
        if (opacity<=0 || radius<=0) return;
        double outer=radius+thickness+1;
        int minX=(int)Math.Floor(cx-outer), maxX=(int)Math.Ceiling(cx+outer);
        int minY=(int)Math.Floor(cy-outer), maxY=(int)Math.Ceiling(cy+outer);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        for (int y=minY;y<=maxY;y++) {
            double dy=y+0.5-cy;
            for (int x=minX;x<=maxX;x++) {
                double dx=x+0.5-cx;
                double band=thickness+0.5-Math.Abs(Math.Sqrt(dx*dx+dy*dy)-radius);
                if (band<=0) continue;
                Blend(rgba,fw,x,y,cr,cg,cb,Math.Min(1,band)*opacity);
            }
        }
    }
    // 头部光：一小团柔光，让指针看着像光源本身。
    void DrawGlow(byte[] rgba, int fw, int fh, double cx, double cy) {
        const double radius=14;
        int minX=(int)Math.Floor(cx-radius), maxX=(int)Math.Ceiling(cx+radius);
        int minY=(int)Math.Floor(cy-radius), maxY=(int)Math.Ceiling(cy+radius);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        for (int y=minY;y<=maxY;y++) {
            double dy=y+0.5-cy;
            for (int x=minX;x<=maxX;x++) {
                double dx=x+0.5-cx;
                double dist=Math.Sqrt(dx*dx+dy*dy);
                if (dist>=radius) continue;
                double k=1-dist/radius;
                Blend(rgba,fw,x,y,228,252,238,k*k*0.45);
            }
        }
    }

    void DrawCapsule(byte[] rgba, int fw, int fh, double x0, double y0, double x1, double y1,
                     double r0, double r1, int cr, int cg, int cb, double opacity) {
        double rmax=Math.Max(r0,r1);
        if (rmax<0.15 || opacity<=0) return;
        int minX=(int)Math.Floor(Math.Min(x0,x1)-rmax-1), maxX=(int)Math.Ceiling(Math.Max(x0,x1)+rmax+1);
        int minY=(int)Math.Floor(Math.Min(y0,y1)-rmax-1), maxY=(int)Math.Ceiling(Math.Max(y0,y1)+rmax+1);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        double dx=x1-x0, dy=y1-y0, lengthSq=dx*dx+dy*dy;
        for (int y=minY;y<=maxY;y++) {
            double py=y+0.5;
            for (int x=minX;x<=maxX;x++) {
                double px=x+0.5, t=0;
                if (lengthSq>0.0001) {
                    t=((px-x0)*dx+(py-y0)*dy)/lengthSq;
                    if (t<0) t=0; else if (t>1) t=1;
                }
                double ex=px-(x0+dx*t), ey=py-(y0+dy*t);
                double cover=(r0+(r1-r0)*t)-Math.Sqrt(ex*ex+ey*ey);
                if (cover<=-1) continue;
                Blend(rgba,fw,x,y,cr,cg,cb,(cover>=0?1:cover+1)*opacity);
            }
        }
    }

    static void Blend(byte[] rgba, int fw, int x, int y, int r, int g, int b, double a) {
        if (a<=0) return;
        if (a>1) a=1;
        int i=(y*fw+x)*4;
        double inv=1-a;
        rgba[i]=(byte)(r*a+rgba[i]*inv);
        rgba[i+1]=(byte)(g*a+rgba[i+1]*inv);
        rgba[i+2]=(byte)(b*a+rgba[i+2]*inv);
    }

    static double Quad(double p0, double p1, double p2, double t) {
        double u=1-t;
        return u*u*p0+2*u*t*p1+t*t*p2;
    }

    static double Decay(double ageMs) {
        if (ageMs<0) ageMs=0;
        if (ageMs>=TRAIL_LIFE_MS) return 0;
        double k=ageMs/TRAIL_LIFE_MS;
        return 1-k*k;
    }

    // 只在光标形状变了时重画：DrawIconEx 会带上系统自己的抗锯齿 alpha，
    // 比直接读 color 位图靠谱（GDI 那条路读出的 alpha 全是 0，边缘会变成硬边）。
    void Load(IntPtr cursor) {
        pixels=null; width=height=hotspotX=hotspotY=0;
        if (bits==IntPtr.Zero) return;
        // 先拿热点再画：DrawIconEx 之后取 IconInfo，热点会变成 0,0。
        IconInfo icon;
        if (!GetIconInfo(cursor,out icon)) return;
        int hotX, hotY;
        try {
            hotX=icon.HotspotX; hotY=icon.HotspotY;
        } finally {
            if (icon.Color!=IntPtr.Zero) DeleteObject(icon.Color);
            if (icon.Mask!=IntPtr.Zero) DeleteObject(icon.Mask);
        }
        if (scratch==null) scratch=new byte[MAX_CURSOR_EDGE*MAX_CURSOR_EDGE*4];
        Array.Clear(scratch,0,scratch.Length);
        Marshal.Copy(scratch,0,bits,scratch.Length);
        if (!DrawIconEx(dc,0,0,cursor,0,0,0,IntPtr.Zero,DI_NORMAL)) return;
        Marshal.Copy(bits,scratch,0,scratch.Length);
        // 位图本来就小，只保留真正有像素的那一块，混合时不必扫整幅 256×256。
        int left=MAX_CURSOR_EDGE, top=MAX_CURSOR_EDGE, right=-1, bottom=-1;
        for (int y=0;y<MAX_CURSOR_EDGE;y++) {
            int row=(y*MAX_CURSOR_EDGE)*4;
            for (int x=0;x<MAX_CURSOR_EDGE;x++) {
                if (scratch[row+x*4+3]==0) continue;
                if (x<left) left=x;
                if (x>right) right=x;
                if (y<top) top=y;
                if (y>bottom) bottom=y;
            }
        }
        if (right<left || bottom<top) return;
        width=right-left+1; height=bottom-top+1;
        pixels=new byte[width*height*4];
        for (int y=0;y<height;y++) Buffer.BlockCopy(scratch,((top+y)*MAX_CURSOR_EDGE+left)*4,pixels,y*width*4,width*4);
        hotspotX=hotX-left; hotspotY=hotY-top;
    }

    // 屏幕叠加层：录制时把同一条光带和脉冲实时画在屏上（不进采集、不抢焦点、鼠标穿透）。
    public void EnableOverlay(int x, int y, int w, int h) {
        if (overlay!=null) return;
        var layer=new OverlayWindow();
        if (layer.Create(x,y,w,h)) overlay=layer;
        else layer.Dispose();
    }

    public void PushOverlay() {
        if (overlay==null || !overlay.Ready) return;
        overlay.Clean();
        double now=lastTrackMs;
        DrawArrowsLayer(overlay.Buffer,overlay.Width,overlay.Height,overlay.OriginX,overlay.OriginY,now);
        DrawTrailLayer(overlay.Buffer,overlay.Width,overlay.Height,overlay.OriginX,overlay.OriginY,now);
        DrawPulsesLayer(overlay.Buffer,overlay.Width,overlay.Height,overlay.OriginX,overlay.OriginY,now);
        DrawKeyLabelLayer(overlay.Buffer,overlay.Width,overlay.Height,overlay.OriginX,overlay.OriginY,now);
        overlay.Present();
    }

    public void DisableOverlay() {
        if (overlay==null) return;
        overlay.Dispose();
        overlay=null;
    }

    // 叠加层用预乘 alpha 累积：背景透明，画一笔就往上叠一笔。
    static void LayerPixel(byte[] buf, int w, int x, int y, int r, int g, int b, double a) {
        if (a<=0) return;
        if (a>1) a=1;
        int i=(y*w+x)*4;
        double inv=1-a;
        buf[i]=(byte)(b*a+buf[i]*inv);
        buf[i+1]=(byte)(g*a+buf[i+1]*inv);
        buf[i+2]=(byte)(r*a+buf[i+2]*inv);
        buf[i+3]=(byte)(255.0*a+buf[i+3]*inv);
    }

    void DrawTrailLayer(byte[] buf, int fw, int fh, int ox, int oy, double now) {
        DrawTrailInto(buf,fw,fh,ox,oy,now,true);
    }

    void DrawPulsesLayer(byte[] buf, int fw, int fh, int ox, int oy, double now) {
        for (int i=0;i<pulses.Count;i++) {
            Pulse p=pulses[i];
            double age=(now-p.T)/PULSE_LIFE_MS;
            if (age<0) age=0;
            if (age>=1) continue;
            int cr, cg, cb, lr, lg, lb;
            PulseColours(p.Kind,out cr,out cg,out cb,out lr,out lg,out lb);
            double cx=p.X-ox, cy=p.Y-oy;
            double ease=1-Math.Pow(1-age,4);
            double bloom=age/0.35;
            double bloomRadius=4.0+Rand(p.Seed,800)*4.5;
            double bloomAlpha=0.26+Rand(p.Seed,801)*0.14;
            if (bloom<1) LayerDisc(buf,fw,fh,cx,cy,bloomRadius+bloom*8,cr,cg,cb,(1-bloom)*bloomAlpha);
            double fade=Math.Pow(1-age,1.1);
            int count=8+(int)(Rand(p.Seed,900)*7);
            for (int k=0;k<count;k++) {
                double angle=2*Math.PI*k/count+(Rand(p.Seed,k)-0.5)*0.9;
                double reach=PARTICLE_SPREAD*(0.32+Rand(p.Seed,k+64)*1.0);
                double dist=reach*ease;
                double cos=Math.Cos(angle), sin=Math.Sin(angle);
                double rr=(1.8+Rand(p.Seed,k+128)*1.6)*(1-age*0.6);
                double alpha=fade*0.95;
                bool light=Rand(p.Seed,k+192)>0.5;
                int pr=light?lr:cr, pg=light?lg:cg, pb=light?lb:cb;
                for (int t=1;t<=2;t++) {
                    double back=dist-t*4.0;
                    if (back<0) break;
                    LayerDisc(buf,fw,fh,cx+cos*back,cy+sin*back,rr*(1-t*0.26),pr,pg,pb,alpha*(1-t*0.4));
                }
                LayerDisc(buf,fw,fh,cx+cos*dist,cy+sin*dist,rr,pr,pg,pb,alpha);
            }
        }
    }

    static void LayerDisc(byte[] buf, int fw, int fh, double cx, double cy, double radius, int cr, int cg, int cb, double opacity) {
        if (opacity<=0 || radius<=0) return;
        int minX=(int)Math.Floor(cx-radius-1), maxX=(int)Math.Ceiling(cx+radius+1);
        int minY=(int)Math.Floor(cy-radius-1), maxY=(int)Math.Ceiling(cy+radius+1);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        for (int y=minY;y<=maxY;y++) {
            double dy=y+0.5-cy;
            for (int x=minX;x<=maxX;x++) {
                double dx=x+0.5-cx;
                double cover=radius-Math.Sqrt(dx*dx+dy*dy);
                if (cover<=-1) continue;
                LayerPixel(buf,fw,x,y,cr,cg,cb,(cover>=0?1:cover+1)*opacity);
            }
        }
    }

    static void LayerCapsule(byte[] buf, int fw, int fh, double x0, double y0, double x1, double y1,
                             double r0, double r1, int cr, int cg, int cb, double opacity) {
        double rmax=Math.Max(r0,r1);
        if (rmax<0.15 || opacity<=0) return;
        int minX=(int)Math.Floor(Math.Min(x0,x1)-rmax-1), maxX=(int)Math.Ceiling(Math.Max(x0,x1)+rmax+1);
        int minY=(int)Math.Floor(Math.Min(y0,y1)-rmax-1), maxY=(int)Math.Ceiling(Math.Max(y0,y1)+rmax+1);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        double dx=x1-x0, dy=y1-y0, lengthSq=dx*dx+dy*dy;
        for (int y=minY;y<=maxY;y++) {
            double py=y+0.5;
            for (int x=minX;x<=maxX;x++) {
                double px=x+0.5, t=0;
                if (lengthSq>0.0001) {
                    t=((px-x0)*dx+(py-y0)*dy)/lengthSq;
                    if (t<0) t=0; else if (t>1) t=1;
                }
                double ex=px-(x0+dx*t), ey=py-(y0+dy*t);
                double cover=(r0+(r1-r0)*t)-Math.Sqrt(ex*ex+ey*ey);
                if (cover<=-1) continue;
                LayerPixel(buf,fw,x,y,cr,cg,cb,(cover>=0?1:cover+1)*opacity);
            }
        }
    }

    static void LayerRing(byte[] buf, int fw, int fh, double cx, double cy, double radius, double thickness, int cr, int cg, int cb, double opacity) {
        if (opacity<=0 || radius<=0) return;
        double outer=radius+thickness+1;
        int minX=(int)Math.Floor(cx-outer), maxX=(int)Math.Ceiling(cx+outer);
        int minY=(int)Math.Floor(cy-outer), maxY=(int)Math.Ceiling(cy+outer);
        if (minX<0) minX=0; if (minY<0) minY=0;
        if (maxX>fw-1) maxX=fw-1; if (maxY>fh-1) maxY=fh-1;
        for (int y=minY;y<=maxY;y++) {
            double dy=y+0.5-cy;
            for (int x=minX;x<=maxX;x++) {
                double dx=x+0.5-cx;
                double dist=Math.Sqrt(dx*dx+dy*dy);
                double band=thickness+0.5-Math.Abs(dist-radius);
                if (band<=0) continue;
                LayerPixel(buf,fw,x,y,cr,cg,cb,Math.Min(1,band)*opacity);
            }
        }
    }

    public void Dispose() {
        samplerStop=true;
        Thread pending=sampler;
        sampler=null;
        if (pending!=null) { try { pending.Join(300); } catch { } }
        DisableOverlay();
        if (dc!=IntPtr.Zero) {
            if (dib!=IntPtr.Zero) {
                if (previous!=IntPtr.Zero) SelectObject(dc,previous);
                DeleteObject(dib);
                dib=IntPtr.Zero;
            }
            DeleteDC(dc); dc=IntPtr.Zero;
        }
        bits=IntPtr.Zero; pixels=null; scratch=null;
    }
}

// 录制期间的屏幕叠加层：透明、置顶、鼠标穿透、不进采集。光带和按下脉冲实时显示在屏幕上，
// 让她录的时候就能看见效果；录进文件的画面仍由 CursorPainter 自己画。
class OverlayWindow {
    const int WS_EX_LAYERED=0x00080000, WS_EX_TRANSPARENT=0x00000020, WS_EX_TOOLWINDOW=0x00000080;
    const int WS_EX_NOACTIVATE=0x08000000, WS_EX_TOPMOST=0x00000008;
    const int WS_POPUP=unchecked((int)0x80000000), WS_VISIBLE=0x10000000;
    const uint WDA_EXCLUDEFROMCAPTURE=0x00000011;
    const int ULW_ALPHA=2;
    const byte AC_SRC_OVER=0, AC_SRC_ALPHA=1;
    const int DIB_RGB_COLORS=0, BI_RGB=0;
    const int ERROR_CLASS_ALREADY_EXISTS=1410;

    [StructLayout(LayoutKind.Sequential, CharSet=CharSet.Unicode)] struct WndClassEx {
        public uint cbSize, style; public IntPtr lpfnWndProc; public int cbClsExtra, cbWndExtra;
        public IntPtr hInstance, hIcon, hCursor, hbrBackground; public string lpszMenuName, lpszClassName; public IntPtr hIconSm;
    }
    [StructLayout(LayoutKind.Sequential)] struct NativeSize { public int cx, cy; }
    [StructLayout(LayoutKind.Sequential)] struct NativeBlend { public byte BlendOp, BlendFlags, SourceConstantAlpha, AlphaFormat; }
    [StructLayout(LayoutKind.Sequential)] struct NativeBitmapHeader {
        public int Size, Width, Height; public short Planes, BitCount;
        public int Compression, SizeImage, XPelsPerMeter, YPelsPerMeter, ClrUsed, ClrImportant;
    }
    [StructLayout(LayoutKind.Sequential)] struct NativeBitmapInfo { public NativeBitmapHeader Header; public int Colors; }

    delegate IntPtr WndProcDelegate(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern ushort RegisterClassEx(ref WndClassEx cls);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern IntPtr CreateWindowEx(int exStyle, string cls, string name, int style,
        int x, int y, int w, int h, IntPtr parent, IntPtr menu, IntPtr inst, IntPtr param);
    [DllImport("user32.dll")] static extern IntPtr DefWindowProc(IntPtr hwnd, uint msg, IntPtr w, IntPtr l);
    [DllImport("user32.dll")] static extern bool DestroyWindow(IntPtr hwnd);
    [DllImport("user32.dll")] static extern bool SetWindowDisplayAffinity(IntPtr hwnd, uint affinity);
    [DllImport("user32.dll")] static extern IntPtr GetDC(IntPtr hwnd);
    [DllImport("user32.dll")] static extern int ReleaseDC(IntPtr hwnd, IntPtr dc);
    [DllImport("user32.dll")] static extern bool UpdateLayeredWindow(IntPtr hwnd, IntPtr dcDest, ref Point ptDst, ref NativeSize size,
        IntPtr dcSrc, ref Point ptSrc, int colorKey, ref NativeBlend blend, int flags);
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode)] static extern IntPtr GetModuleHandle(string name);
    [DllImport("gdi32.dll")] static extern IntPtr CreateCompatibleDC(IntPtr dc);
    [DllImport("gdi32.dll")] static extern bool DeleteDC(IntPtr dc);
    [DllImport("gdi32.dll")] static extern IntPtr SelectObject(IntPtr dc, IntPtr obj);
    [DllImport("gdi32.dll")] static extern bool DeleteObject(IntPtr obj);
    [DllImport("gdi32.dll")] static extern IntPtr CreateDIBSection(IntPtr dc, ref NativeBitmapInfo info, uint usage, out IntPtr bits, IntPtr section, uint offset);

    static readonly WndProcDelegate Proc=DefProc;
    static bool classRegistered;
    static IntPtr DefProc(IntPtr hwnd, uint msg, IntPtr w, IntPtr l) { return DefWindowProc(hwnd,msg,w,l); }

    IntPtr hwnd, screenDc, memDc, dib, previous, bits;
    int width, height, originX, originY;
    public byte[] Buffer;
    public bool Ready { get { return hwnd!=IntPtr.Zero && Buffer!=null && bits!=IntPtr.Zero; } }
    public int Width { get { return width; } }
    public int Height { get { return height; } }
    public int OriginX { get { return originX; } }
    public int OriginY { get { return originY; } }

    public bool Create(int x, int y, int w, int h) {
        if (w<1 || h<1) return false;
        width=w; height=h; originX=x; originY=y;
        IntPtr instance=GetModuleHandle(null);
        if (!classRegistered) {
            var cls=new WndClassEx {
                cbSize=(uint)Marshal.SizeOf(typeof(WndClassEx)),
                lpfnWndProc=Marshal.GetFunctionPointerForDelegate(Proc),
                hInstance=instance,
                lpszClassName="JiegeTuCursorOverlay"
            };
            if (RegisterClassEx(ref cls)==0 && Marshal.GetLastWin32Error()!=ERROR_CLASS_ALREADY_EXISTS) return false;
            classRegistered=true;
        }
        int ex=WS_EX_LAYERED|WS_EX_TRANSPARENT|WS_EX_TOOLWINDOW|WS_EX_NOACTIVATE|WS_EX_TOPMOST;
        hwnd=CreateWindowEx(ex,"JiegeTuCursorOverlay","",WS_POPUP|WS_VISIBLE,x,y,w,h,IntPtr.Zero,IntPtr.Zero,instance,IntPtr.Zero);
        if (hwnd==IntPtr.Zero) return false;
        // 屏幕上看得到，但采集看不到：录出来的画面仍由 CursorPainter 自己画一份。
        try { SetWindowDisplayAffinity(hwnd,WDA_EXCLUDEFROMCAPTURE); } catch { /* 旧系统不支持就当普通透明窗。 */ }
        screenDc=GetDC(IntPtr.Zero);
        if (screenDc==IntPtr.Zero) { Dispose(); return false; }
        memDc=CreateCompatibleDC(screenDc);
        if (memDc==IntPtr.Zero) { Dispose(); return false; }
        var info=new NativeBitmapInfo { Header=new NativeBitmapHeader {
            Size=Marshal.SizeOf(typeof(NativeBitmapHeader)), Width=w, Height=-h,
            Planes=1, BitCount=32, Compression=BI_RGB } };
        dib=CreateDIBSection(screenDc,ref info,DIB_RGB_COLORS,out bits,IntPtr.Zero,0);
        if (dib==IntPtr.Zero) { bits=IntPtr.Zero; Dispose(); return false; }
        previous=SelectObject(memDc,dib);
        Buffer=new byte[w*h*4];
        return true;
    }

    // 整幅推上去：分层窗口每次都是一整张预乘 ARGB，区域一般在 2K 以内，20 帧能吃住。
    public void Present() {
        if (!Ready) return;
        Marshal.Copy(Buffer,0,bits,Buffer.Length);
        var destination=new Point { X=originX, Y=originY };
        var source=new Point { X=0, Y=0 };
        var size=new NativeSize { cx=width, cy=height };
        var blend=new NativeBlend { BlendOp=AC_SRC_OVER, BlendFlags=0, SourceConstantAlpha=255, AlphaFormat=AC_SRC_ALPHA };
        UpdateLayeredWindow(hwnd,screenDc,ref destination,ref size,memDc,ref source,0,ref blend,ULW_ALPHA);
    }

    public void Clean() {
        if (Buffer!=null) Array.Clear(Buffer,0,Buffer.Length);
    }

    public void Dispose() {
        if (memDc!=IntPtr.Zero) {
            if (dib!=IntPtr.Zero) {
                if (previous!=IntPtr.Zero) SelectObject(memDc,previous);
                DeleteObject(dib);
                dib=IntPtr.Zero;
            }
            DeleteDC(memDc); memDc=IntPtr.Zero;
        }
        if (screenDc!=IntPtr.Zero) { ReleaseDC(IntPtr.Zero,screenDc); screenDc=IntPtr.Zero; }
        if (hwnd!=IntPtr.Zero) { DestroyWindow(hwnd); hwnd=IntPtr.Zero; }
        bits=IntPtr.Zero; Buffer=null;
    }
}

// Pure geometry/serialization helpers for the bounded base and detail queries. No window or
// desktop access happens here; the in-memory self-test shares this exact clipping and cap logic.
class WindowRegionGeometry {
    public const int MinSize = 8;
    public const int MaxRegionsPerRow = 128;
    public const int MaxRegionsTotal = 256;
    public const int MaxRows = 128;
    public const int MaxPayloadBytes = 65536;

    public class Row {
        public Rect Bounds;
        public bool HasClient;
        public Rect Client;
        public bool Blocked;
        public string NativeKey="";
        public bool DetailRoot;
        public List<Rect> Regions = new List<Rect>();
        public Rect Container { get { return HasClient ? Client : Bounds; } }
    }

    public static string RectJson(Rect r) {
        return "{\"x\":"+r.Left+",\"y\":"+r.Top+",\"width\":"+(r.Right-r.Left)+",\"height\":"+(r.Bottom-r.Top)+"}";
    }
    public static string MakeNativeKey(uint pid, uint tid, IntPtr hwnd) {
        return pid.ToString("x8",System.Globalization.CultureInfo.InvariantCulture)+":"+
            tid.ToString("x8",System.Globalization.CultureInfo.InvariantCulture)+":"+
            unchecked((ulong)hwnd.ToInt64()).ToString("x16",System.Globalization.CultureInfo.InvariantCulture);
    }
    // Clip into the container and drop anything smaller than the minimum element size.
    // All arithmetic is done in 64 bits: raw coordinates may be int.MinValue/int.MaxValue.
    public static bool TryNormalize(Rect raw, Rect container, out Rect result) {
        long left=Math.Max((long)raw.Left,(long)container.Left), top=Math.Max((long)raw.Top,(long)container.Top);
        long right=Math.Min((long)raw.Right,(long)container.Right), bottom=Math.Min((long)raw.Bottom,(long)container.Bottom);
        if (right-left<MinSize || bottom-top<MinSize) { result=raw; return false; }
        result=new Rect {Left=(int)left,Top=(int)top,Right=(int)right,Bottom=(int)bottom};
        return true;
    }
    // Drop duplicates and rectangles identical to their container; keep the first ones in order.
    public static void Merge(List<Rect> raw, Rect container, List<Rect> output) {
        foreach (var rect in raw) {
            if (output.Count>=MaxRegionsPerRow) break;
            if (rect.Left==container.Left && rect.Top==container.Top && rect.Right==container.Right && rect.Bottom==container.Bottom) continue;
            bool duplicate=false;
            foreach (var existing in output) {
                if (existing.Left==rect.Left && existing.Top==rect.Top && existing.Right==rect.Right && existing.Bottom==rect.Bottom) { duplicate=true; break; }
            }
            if (duplicate) continue;
            output.Add(rect);
        }
    }
    // Keep the total number of element rectangles within the global budget, highest rows first.
    public static void ApplyGlobalCap(List<Row> rows) {
        int total=0;
        for (int i=0;i<rows.Count;i++) {
            var regions=rows[i].Regions;
            int room=MaxRegionsTotal-total;
            if (room<=0) { regions.Clear(); continue; }
            if (regions.Count>room) regions.RemoveRange(room,regions.Count-room);
            total+=regions.Count;
        }
    }
    public static string RowJson(Row row, bool includeRegions) {
        string client=row.HasClient?RectJson(row.Client):"null";
        // Our own windows are never selectable and never carry element regions.
        if (row.Blocked) return "{\"blocked\":true,\"bounds\":"+RectJson(row.Bounds)+",\"client\":null}";
        if (!includeRegions || row.Regions.Count==0) return "{\"bounds\":"+RectJson(row.Bounds)+",\"client\":"+client+"}";
        var parts=new List<string>();
        foreach (var rect in row.Regions) parts.Add(RectJson(rect));
        return "{\"bounds\":"+RectJson(row.Bounds)+",\"client\":"+client+",\"regions\":["+String.Join(",",parts.ToArray())+"]}";
    }
    static string SnapshotRowJson(Row row, bool includeRegions) {
        string json=RowJson(row,includeRegions);
        if (row.Blocked || String.IsNullOrEmpty(row.NativeKey)) return json;
        int end=json.Length-1;
        return json.Substring(0,end)+",\"nativeKey\":\""+row.NativeKey+"\""+
            (row.DetailRoot?",\"detailRoot\":true":"")+"}";
    }
    static string BuildJson(List<Row> rows, bool includeRegions, bool includeIdentity) {
        var parts=new List<string>();
        for (int i=0;i<rows.Count && i<MaxRows;i++) parts.Add(includeIdentity?SnapshotRowJson(rows[i],includeRegions):RowJson(rows[i],includeRegions));
        return "["+String.Join(",",parts.ToArray())+"]";
    }
    // Regions are expendable: drop them before ever dropping a usable top-level geometry.
    static string SerializeCore(List<Row> rows, bool includeIdentity) {
        string json=BuildJson(rows,true,includeIdentity);
        if (Encoding.UTF8.GetByteCount(json)<=MaxPayloadBytes) return json;
        for (int i=rows.Count-1;i>=0;i--) {
            if (rows[i].Regions.Count==0) continue;
            rows[i].Regions.Clear();
            json=BuildJson(rows,true,includeIdentity);
            if (Encoding.UTF8.GetByteCount(json)<=MaxPayloadBytes) return json;
        }
        json=BuildJson(rows,false,includeIdentity);
        if (Encoding.UTF8.GetByteCount(json)<=MaxPayloadBytes) return json;
        while (rows.Count>1 && Encoding.UTF8.GetByteCount(BuildJson(rows,false,includeIdentity))>MaxPayloadBytes) rows.RemoveAt(rows.Count-1);
        return BuildJson(rows,false,includeIdentity);
    }
    public static string Serialize(List<Row> rows) { return SerializeCore(rows,false); }
    public static string SerializeSnapshot(List<Row> rows) { return SerializeCore(rows,true); }
}

// A separate bounded detail process probes only the 1–2 exact roots selected by the base
// snapshot. Each root gets a dedicated COM STA/PMv2 worker; no names, values or actions are read.
class MsaaWindowRegionQuery {
    public const int BudgetMs=350;
    public const int MaxRoots=2;
    // The count-only diagnostic may look at more roots than the live query probes.
    public const int ReportMaxRoots=16;
    public const int MaxVisits=512;
    public const int MaxDepth=32;
    public const int BatchSize=32;
    const int StateInvisible=0x00008000;
    const int StateOffscreen=0x00010000;
    const int RoleWindow=0x09;
    const int RoleClient=0x0A;
    const int RoleDocument=0x0F;
    const int RolePane=0x10;
    const int RoleGrouping=0x14;
    const int RoleStaticText=0x29;
    const int RoleText=0x2A;
    const uint ObjIdClient=0xFFFFFFFC;
    const uint GaRoot=2;

    [StructLayout(LayoutKind.Sequential)] struct NativePoint { public int X,Y; }
    [DllImport("ole32.dll")] static extern int CoInitializeEx(IntPtr reserved,uint flags);
    [DllImport("ole32.dll")] static extern void CoUninitialize();
    [DllImport("oleacc.dll",PreserveSig=true)] static extern int AccessibleObjectFromWindow(IntPtr hwnd,uint objectId,ref Guid interfaceId,[MarshalAs(UnmanagedType.Interface)] out Accessibility.IAccessible accessible);
    [DllImport("oleacc.dll",PreserveSig=true)] static extern int AccessibleChildren([MarshalAs(UnmanagedType.Interface)] Accessibility.IAccessible container,int childStart,int childCount,[Out,MarshalAs(UnmanagedType.LPArray,ArraySubType=UnmanagedType.Struct,SizeParamIndex=2)] object[] children,out int obtained);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")] static extern bool IsWindow(IntPtr hwnd);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr hwnd);
    [DllImport("user32.dll")] static extern bool IsIconic(IntPtr hwnd);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr hwnd,out uint pid);
    [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr hwnd,uint flags);
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr hwnd,out Rect rect);
    [DllImport("user32.dll")] static extern bool GetClientRect(IntPtr hwnd,out Rect rect);
    [DllImport("user32.dll")] static extern bool ClientToScreen(IntPtr hwnd,ref NativePoint point);
    [DllImport("dwmapi.dll",EntryPoint="DwmGetWindowAttribute")] static extern int DwmRect(IntPtr hwnd,int attribute,out Rect rect,int size);
    [DllImport("dwmapi.dll",EntryPoint="DwmGetWindowAttribute")] static extern int DwmInt(IntPtr hwnd,int attribute,out int value,int size);

    // Count-only diagnostics for one probe target: stage and status tokens plus counters.
    // Never a coordinate, a handle, a pid, a title or any text.
    public sealed class ProbeCounters {
        readonly object gate=new object();
        string stage="queued", status="";
        bool sealedStage;
        int comInitHr, objectHr, childCount, children, visited, visible, filtered, geometryOk, geometryFailed;
        int roleStateFailed, invisible, roleRejected, levels;
        readonly Dictionary<int,int> roleCounts=new Dictionary<int,int>();
        readonly Dictionary<int,int> roleLocated=new Dictionary<int,int>();
        readonly Dictionary<int,int> roleSmaller=new Dictionary<int,int>();
        public void SetStage(string nextStage,string nextStatus) { lock (gate) { if (sealedStage) return; stage=nextStage; status=nextStatus; } }
        // A budget miss is final: the worker may still be inside a provider call.
        public void SealStage(string nextStage,string nextStatus) { lock (gate) { sealedStage=true; stage=nextStage; status=nextStatus; } }
        public void SetComInitHr(int value) { lock (gate) comInitHr=value; }
        public void SetObjectHr(int value) { lock (gate) objectHr=value; }
        public void SetChildCount(int value) { lock (gate) childCount=value; }
        public void SetLevels(int value) { lock (gate) { if (value>levels) levels=value; } }
        public int ChildCountValue() { lock (gate) return childCount; }
        public void AddChildren(int value) { lock (gate) children+=value; }
        public void AddVisited() { lock (gate) visited++; }
        public void AddVisible() { lock (gate) visible++; }
        public void AddFiltered() { lock (gate) filtered++; }
        public void AddRoleStateFailed() { lock (gate) roleStateFailed++; }
        public void AddInvisible() { lock (gate) invisible++; }
        public void AddRoleRejected() { lock (gate) roleRejected++; }
        // Role numbers are standard MSAA constants: a histogram carries no window identity.
        public void AddRole(int role) {
            lock (gate) {
                int current;
                roleCounts.TryGetValue(role,out current);
                roleCounts[role]=current+1;
            }
        }
        // Diagnostic only: how many children of a role have a usable rectangle, and how many of
        // those are strictly smaller than the client area (a real sub-element).
        public void AddLocated(int role,bool smaller) {
            lock (gate) {
                int current;
                roleLocated.TryGetValue(role,out current);
                roleLocated[role]=current+1;
                if (smaller) {
                    int smallerCurrent;
                    roleSmaller.TryGetValue(role,out smallerCurrent);
                    roleSmaller[role]=smallerCurrent+1;
                }
            }
        }
        public void AddGeometry(bool ok) { lock (gate) { if (ok) geometryOk++; else geometryFailed++; } }
        public string Describe(bool finalized) {
            lock (gate) {
                var roles=new List<string>();
                var keys=new List<int>(roleCounts.Keys); keys.Sort();
                foreach (var key in keys) {
                    int located; roleLocated.TryGetValue(key,out located);
                    int smaller; roleSmaller.TryGetValue(key,out smaller);
                    roles.Add("\""+key.ToString(System.Globalization.CultureInfo.InvariantCulture)+"\":{\"count\":"+roleCounts[key]+
                        ",\"located\":"+located+",\"smaller\":"+smaller+"}");
                }
                return "{\"stage\":\""+stage+"\",\"status\":\""+status+"\",\"comInitHr\":"+comInitHr+
                    ",\"objectHr\":"+objectHr+",\"childCount\":"+childCount+",\"children\":"+children+
                    ",\"visited\":"+visited+",\"visible\":"+visible+",\"filtered\":"+filtered+
                    ",\"roleStateFailed\":"+roleStateFailed+",\"invisible\":"+invisible+",\"roleRejected\":"+roleRejected+
                    ",\"geometry\":"+geometryOk+",\"geometryFailed\":"+geometryFailed+",\"levels\":"+levels+
                    ",\"roles\":{"+String.Join(",",roles.ToArray())+"}"+
                    ",\"finalized\":"+(finalized?"true":"false")+"}";
            }
        }
    }
    public sealed class Target {
        public string NativeKey="";
        public uint Pid,Tid;
        public ulong RawHwnd;
        public IntPtr Hwnd;
        public Rect Bounds,Client;
        public List<Rect> Regions=new List<Rect>();
        public ProbeCounters Counters=new ProbeCounters();
        public bool Finalized;
    }
    sealed class ProbeJob {
        public Target Target;
        public Thread Worker;
        public bool Started;
        public ProbeJob(Target target) { Target=target; }
    }

    public static bool IsVisibleState(int state) { return (state&(StateInvisible|StateOffscreen))==0; }
    // Roles that are never selectable, whatever rectangle they carry.
    public static bool IsBlockedRole(int role) {
        return role==RoleWindow || role==RoleClient || role==RoleDocument || role==RoleStaticText;
    }
    // Container roles may only become a candidate when their normalized rectangle is a strictly
    // proper subrectangle of the client area: a container that covers the whole client is just
    // the fallback rectangle, not a selectable element.
    public static bool IsContainerRole(int role) { return role==RolePane || role==RoleGrouping; }
    public static bool IsCandidateRole(int role) {
        if (role<=0) return false;
        if (IsBlockedRole(role) || IsContainerRole(role)) return false;
        return true;
    }
    // Strictly inside the container: not identical to it.
    public static bool IsStrictSubrectangle(Rect rect,Rect container) {
        return rect.Left>container.Left || rect.Top>container.Top || rect.Right<container.Right || rect.Bottom<container.Bottom;
    }
    static bool ValidRect(Rect rect) {
        return Math.Abs((long)rect.Left)<=1000000 && Math.Abs((long)rect.Top)<=1000000 &&
            (long)rect.Right-rect.Left>0 && (long)rect.Bottom-rect.Top>0 &&
            (long)rect.Right-rect.Left<=4000000 && (long)rect.Bottom-rect.Top<=4000000;
    }
    static bool Same(Rect a,Rect b) {
        return a.Left==b.Left && a.Top==b.Top && a.Right==b.Right && a.Bottom==b.Bottom;
    }
    static bool TryParseKey(string value,out uint pid,out uint tid,out ulong hwnd) {
        pid=0; tid=0; hwnd=0;
        if (value==null || value.Length!=34 || value[8]!=':' || value[17]!=':') return false;
        for (int i=0;i<value.Length;i++) {
            if (i==8 || i==17) continue;
            char c=value[i]; if (!((c>='0'&&c<='9')||(c>='a'&&c<='f'))) return false;
        }
        return UInt32.TryParse(value.Substring(0,8),System.Globalization.NumberStyles.AllowHexSpecifier,System.Globalization.CultureInfo.InvariantCulture,out pid) && pid!=0 &&
            UInt32.TryParse(value.Substring(9,8),System.Globalization.NumberStyles.AllowHexSpecifier,System.Globalization.CultureInfo.InvariantCulture,out tid) && tid!=0 &&
            UInt64.TryParse(value.Substring(18,16),System.Globalization.NumberStyles.AllowHexSpecifier,System.Globalization.CultureInfo.InvariantCulture,out hwnd) && hwnd!=0;
    }
    static bool TryParseRect(string[] args,int offset,out Rect rect) {
        rect=new Rect(); int x,y,width,height;
        if (!Int32.TryParse(args[offset],System.Globalization.NumberStyles.AllowLeadingSign,System.Globalization.CultureInfo.InvariantCulture,out x) ||
            !Int32.TryParse(args[offset+1],System.Globalization.NumberStyles.AllowLeadingSign,System.Globalization.CultureInfo.InvariantCulture,out y) ||
            !Int32.TryParse(args[offset+2],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out width) ||
            !Int32.TryParse(args[offset+3],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out height)) return false;
        long right=(long)x+width,bottom=(long)y+height;
        if (Math.Abs((long)x)>1000000 || Math.Abs((long)y)>1000000 || width<1 || height<1 || width>4000000 || height>4000000 ||
            right>Int32.MaxValue || right<Int32.MinValue || bottom>Int32.MaxValue || bottom<Int32.MinValue) return false;
        rect=new Rect {Left=x,Top=y,Right=(int)right,Bottom=(int)bottom};
        return ValidRect(rect);
    }
    static bool Inside(Rect rect,Rect container) {
        return rect.Left>=container.Left && rect.Top>=container.Top && rect.Right<=container.Right && rect.Bottom<=container.Bottom;
    }
    public static List<Target> ParseTargets(uint ownPid,string[] args,string mode,int maxRoots) {
        if (args==null || args.Length<11 || args.Length>2+maxRoots*9 || (args.Length-2)%9!=0 || args[0]!=mode) throw new Exception("invalid-arguments");
        uint parsedOwn;
        if (!UInt32.TryParse(args[1],System.Globalization.NumberStyles.None,System.Globalization.CultureInfo.InvariantCulture,out parsedOwn) || parsedOwn==0 || parsedOwn!=ownPid) throw new Exception("invalid-arguments");
        int count=(args.Length-2)/9; if (count<1 || count>maxRoots) throw new Exception("invalid-arguments");
        var targets=new List<Target>(); var keys=new HashSet<string>(); var handles=new HashSet<ulong>();
        for (int i=0;i<count;i++) {
            int start=2+i*9; uint pid,tid; ulong hwnd;
            if (!TryParseKey(args[start],out pid,out tid,out hwnd) || pid==ownPid || !keys.Add(args[start]) || !handles.Add(hwnd)) throw new Exception("invalid-arguments");
            Rect bounds,client;
            if (!TryParseRect(args,start+1,out bounds) || !TryParseRect(args,start+5,out client) || !Inside(client,bounds)) throw new Exception("invalid-arguments");
            var target=new Target {NativeKey=args[start],Pid=pid,Tid=tid,RawHwnd=hwnd,Hwnd=unchecked((IntPtr)(long)hwnd),Bounds=bounds,Client=client};
            targets.Add(target);
        }
        return targets;
    }
    // Rebuild a probe target from a base snapshot row: the private key carries the identity and
    // the geometry is the one the snapshot already published.
    public static bool TryBuildTarget(string nativeKey,Rect bounds,Rect client,out Target target) {
        target=null;
        uint pid,tid; ulong hwnd;
        if (!TryParseKey(nativeKey,out pid,out tid,out hwnd)) return false;
        if (!ValidRect(bounds) || !ValidRect(client) || !Inside(client,bounds)) return false;
        target=new Target {NativeKey=nativeKey,Pid=pid,Tid=tid,RawHwnd=hwnd,Hwnd=unchecked((IntPtr)(long)hwnd),Bounds=bounds,Client=client};
        return true;
    }
    // Root validation with a specific reason: the stage tells which check stopped the probe.
    public static bool ValidateRoot(Target target,out string status) {
        status="ok";
        if (!IsWindow(target.Hwnd)) { status="invalid-window"; return false; }
        if (!IsWindowVisible(target.Hwnd)) { status="not-visible"; return false; }
        if (IsIconic(target.Hwnd)) { status="minimized"; return false; }
        if (GetAncestor(target.Hwnd,GaRoot)!=target.Hwnd) { status="not-root"; return false; }
        uint pid; uint tid=GetWindowThreadProcessId(target.Hwnd,out pid);
        if (tid==0) { status="no-thread"; return false; }
        if (pid!=target.Pid) { status="pid-mismatch"; return false; }
        if (tid!=target.Tid) { status="tid-mismatch"; return false; }
        int cloaked;
        if (DwmInt(target.Hwnd,14,out cloaked,4)!=0 || cloaked!=0) { status="cloaked"; return false; }
        Rect bounds;
        if (DwmRect(target.Hwnd,9,out bounds,Marshal.SizeOf(typeof(Rect)))!=0 && !GetWindowRect(target.Hwnd,out bounds)) { status="bounds-unavailable"; return false; }
        if (!ValidRect(bounds)) { status="bounds-invalid"; return false; }
        Rect localClient; if (!GetClientRect(target.Hwnd,out localClient)) { status="client-unavailable"; return false; }
        var a=new NativePoint {X=localClient.Left,Y=localClient.Top}; var b=new NativePoint {X=localClient.Right,Y=localClient.Bottom};
        if (!ClientToScreen(target.Hwnd,ref a) || !ClientToScreen(target.Hwnd,ref b)) { status="client-unavailable"; return false; }
        var client=new Rect {Left=Math.Max(bounds.Left,a.X),Top=Math.Max(bounds.Top,a.Y),Right=Math.Min(bounds.Right,b.X),Bottom=Math.Min(bounds.Bottom,b.Y)};
        if (!ValidRect(client)) { status="client-invalid"; return false; }
        if (!Same(bounds,target.Bounds)) { status="bounds-changed"; return false; }
        if (!Same(client,target.Client)) { status="client-changed"; return false; }
        return true;
    }
    static bool CurrentRootMatches(Target target) {
        string status;
        return ValidateRoot(target,out status);
    }
    static bool TryRoleState(Accessibility.IAccessible accessible,object child,out int role,out int state) {
        role=0; state=0;
        try {
            object roleValue=accessible.get_accRole(child), stateValue=accessible.get_accState(child);
            if (!(roleValue is int) || !(stateValue is int)) return false;
            role=(int)roleValue; state=(int)stateValue; return true;
        } catch { return false; }
    }
    static bool TryLocation(Accessibility.IAccessible accessible,object child,Rect container,out Rect result) {
        result=new Rect();
        try {
            int left,top,width,height; accessible.accLocation(out left,out top,out width,out height,child);
            long right=(long)left+width,bottom=(long)top+height;
            if (Math.Abs((long)left)>1000000 || Math.Abs((long)top)>1000000 || width<1 || height<1 || width>4000000 || height>4000000 ||
                right>Int32.MaxValue || right<Int32.MinValue || bottom>Int32.MaxValue || bottom<Int32.MinValue) return false;
            var raw=new Rect {Left=left,Top=top,Right=(int)right,Bottom=(int)bottom};
            return WindowRegionGeometry.TryNormalize(raw,container,out result);
        } catch { return false; }
    }
    // Diagnostic only: the raw rectangle of a child, without clipping or the minimum size rule.
    static bool TryRawLocation(Accessibility.IAccessible accessible,object child,out Rect result) {
        result=new Rect();
        try {
            int left,top,width,height; accessible.accLocation(out left,out top,out width,out height,child);
            long right=(long)left+width,bottom=(long)top+height;
            if (width<1 || height<1 || Math.Abs((long)left)>1000000 || Math.Abs((long)top)>1000000 ||
                right>Int32.MaxValue || right<Int32.MinValue || bottom>Int32.MaxValue || bottom<Int32.MinValue) return false;
            result=new Rect {Left=left,Top=top,Right=(int)right,Bottom=(int)bottom};
            return true;
        } catch { return false; }
    }
    // Returns -1 when the enumeration failed, 0 when the provider exposes no children,
    // 1 when children were seen but produced no usable rectangle and 2 when regions exist.
    static int Walk(Accessibility.IAccessible parent,Rect container,int depth,int[] visits,List<Rect> output,ProbeCounters counters,bool diagnose) {
        if (depth>=MaxDepth || visits[0]>=MaxVisits || output.Count>=WindowRegionGeometry.MaxRegionsPerRow) return 1;
        int childCount;
        try { childCount=parent.accChildCount; } catch { return -1; }
        if (depth==0) counters.SetChildCount(childCount);
        counters.SetLevels(depth);
        if (childCount<=0) return 0;
        for (int start=0;start<childCount && visits[0]<MaxVisits && output.Count<WindowRegionGeometry.MaxRegionsPerRow;) {
            int request=Math.Min(BatchSize,Math.Min(childCount-start,MaxVisits-visits[0]));
            if (request<=0) break;
            var children=new object[request]; int obtained=0; int hr;
            try { hr=AccessibleChildren(parent,start,request,children,out obtained); } catch { return -1; }
            if (hr<0 || obtained<=0 || obtained>request) {
                for (int i=0;i<Math.Min(Math.Max(obtained,0),children.Length);i++) ReleaseVariant(children[i]);
                if (hr<0) return -1;
                break;
            }
            counters.AddChildren(obtained);
            for (int i=0;i<obtained;i++) {
                object value=children[i];
                // A visit/output cap may stop the traversal mid batch: the remaining populated
                // VARIANTs are still released below, so no child outlives this STA apartment.
                if (visits[0]<MaxVisits && output.Count<WindowRegionGeometry.MaxRegionsPerRow) {
                    visits[0]++;
                    counters.AddVisited();
                    Accessibility.IAccessible childAccessible=value as Accessibility.IAccessible;
                    object childId;
                    if (value is int) childId=value;
                    else if (childAccessible!=null) childId=0;
                    else childId=null;
                    if (childId!=null) {
                        int role,state;
                        if (TryRoleState(childAccessible??parent,childId,out role,out state)) {
                            counters.AddRole(role);
                            if (IsVisibleState(state)) {
                                counters.AddVisible();
                                if (diagnose) {
                                    Rect raw;
                                    if (TryRawLocation(childAccessible??parent,childId,out raw)) {
                                        bool smaller=IsStrictSubrectangle(raw,container);
                                        counters.AddLocated(role,smaller);
                                    }
                                }
                                Rect rect=new Rect();
                                // Blocked roles never get a location call; container roles need one
                                // to tell a proper subrectangle from the whole client.
                                bool located=!IsBlockedRole(role) && TryLocation(childAccessible??parent,childId,container,out rect);
                                if (IsBlockedRole(role)) { counters.AddRoleRejected(); counters.AddFiltered(); }
                                else if (IsContainerRole(role)) {
                                    if (located && IsStrictSubrectangle(rect,container)) { output.Add(rect); counters.AddGeometry(true); }
                                    else { counters.AddRoleRejected(); counters.AddFiltered(); if (located) counters.AddGeometry(false); }
                                } else {
                                    if (located) { output.Add(rect); counters.AddGeometry(true); }
                                    else counters.AddGeometry(false);
                                }
                                if (childAccessible!=null && depth+1<MaxDepth) Walk(childAccessible,container,depth+1,visits,output,counters,diagnose);
                            } else { counters.AddInvisible(); counters.AddFiltered(); }
                        } else { counters.AddRoleStateFailed(); counters.AddFiltered(); }
                    }
                }
                ReleaseVariant(value);
            }
            start+=obtained;
            if (obtained<request) break;
        }
        return output.Count>0 ? 2 : 1;
    }
    static void ReleaseVariant(object value) {
        try { if (value!=null && Marshal.IsComObject(value)) Marshal.ReleaseComObject(value); } catch { }
    }
    // The staged probe: the stage token names the last check that ran, the status token says
    // why it stopped. Both are stable strings, so a report never carries identifying data.
    static void Probe(Target target,bool diagnose) {
        ProbeCounters counters=target.Counters;
        string status;
        // The base snapshot was taken in a per-monitor-v2 thread, so the validation must compare
        // physical coordinates: the awareness context has to be set before the first window call.
        // A fresh thread otherwise inherits the process default and reads virtualized client
        // rectangles, which never match the snapshot.
        IntPtr previous=SetThreadDpiAwarenessContext(new IntPtr(-4));
        if (previous==IntPtr.Zero) { counters.SetStage("dpi-context","failed"); return; }
        int initialized=CoInitializeEx(IntPtr.Zero,2);
        counters.SetComInitHr(initialized);
        if (initialized<0) { counters.SetStage("com-init","failed"); SetThreadDpiAwarenessContext(previous); return; }
        counters.SetStage("com-init","ok");
        Accessibility.IAccessible root=null;
        try {
            if (!ValidateRoot(target,out status)) { counters.SetStage("validate",status); return; }
            counters.SetStage("validate","ok");
            Guid iid=new Guid("618736e0-3c3d-11cf-810c-00aa00389b71");
            int objectHr=AccessibleObjectFromWindow(target.Hwnd,ObjIdClient,ref iid,out root);
            counters.SetObjectHr(objectHr);
            if (objectHr<0 || root==null) { counters.SetStage("object","failed"); return; }
            counters.SetStage("object","ok");
            int walk=Walk(root,target.Client,0,new int[1],target.Regions,counters,diagnose);
            if (walk<0) { counters.SetStage("children","failed"); return; }
            if (counters.ChildCountValue()==0) { counters.SetStage("children","empty"); return; }
            counters.SetStage("geometry",walk>=2?"ok":"empty");
            if (!ValidateRoot(target,out status)) { target.Regions.Clear(); counters.SetStage("post-validate","changed"); return; }
            counters.SetStage("done",target.Regions.Count>0?"regions":"empty");
        } catch { counters.SetStage("provider","exception"); }
        finally {
            ReleaseVariant(root);
            SetThreadDpiAwarenessContext(previous);
            CoUninitialize();
        }
    }
    // Only finalized targets are serialized: a worker that ran out of budget may still be inside
    // a provider call, so its region list must never be read or written out.
    public static string BuildJson(List<Target> targets) {
        var rows=new List<string>();
        foreach (var target in targets) {
            if (!target.Finalized) continue;
            if (target.Regions.Count==0) continue;
            var regions=new List<string>(); foreach (var rect in target.Regions) regions.Add(WindowRegionGeometry.RectJson(rect));
            rows.Add("{\"nativeKey\":\""+target.NativeKey+"\",\"bounds\":"+WindowRegionGeometry.RectJson(target.Bounds)+
                ",\"client\":"+WindowRegionGeometry.RectJson(target.Client)+",\"regions\":["+String.Join(",",regions.ToArray())+"]}");
        }
        return "["+String.Join(",",rows.ToArray())+"]";
    }
    // Runs the production probe jobs under the same total budget and returns the finalized roots.
    public static List<Target> RunJobs(List<Target> targets,bool diagnose) {
        var jobs=new List<ProbeJob>();
        foreach (var target in targets) {
            var job=new ProbeJob(target);
            job.Worker=new Thread(delegate() { try { Probe(target,diagnose); } catch { } });
            job.Worker.IsBackground=true; job.Worker.Name="window-region-msaa-sta";
            try { job.Worker.SetApartmentState(ApartmentState.STA); job.Worker.Start(); job.Started=true; } catch { }
            jobs.Add(job);
        }
        var timer=Stopwatch.StartNew();
        var finalized=new List<Target>();
        foreach (var job in jobs) {
            if (!job.Started) { job.Target.Counters.SealStage("queued","not-started"); continue; }
            int remaining=BudgetMs-(int)timer.ElapsedMilliseconds;
            bool finished=remaining>0?job.Worker.Join(remaining):!job.Worker.IsAlive;
            if (!finished) {
                // The worker may still be inside a provider call: seal the stage and leave its
                // region list alone.
                job.Target.Counters.SealStage("deadline","budget");
                continue;
            }
            var rawRegions=new List<Rect>(job.Target.Regions);
            job.Target.Regions.Clear();
            var normalized=new List<Rect>();
            foreach (var raw in rawRegions) { Rect rect; if (WindowRegionGeometry.TryNormalize(raw,job.Target.Client,out rect)) normalized.Add(rect); }
            WindowRegionGeometry.Merge(normalized,job.Target.Client,job.Target.Regions);
            job.Target.Finalized=true;
            finalized.Add(job.Target);
        }
        return finalized;
    }
    public static void Write(Stream output,uint ownPid,string[] args) {
        var targets=ParseTargets(ownPid,args,"--window-regions-msaa",MaxRoots);
        RunJobs(targets,false);
        string json=BuildJson(targets);
        byte[] bytes=Encoding.UTF8.GetBytes(json);
        if (bytes.Length>WindowRegionGeometry.MaxPayloadBytes) bytes=Encoding.UTF8.GetBytes("[]");
        output.Write(bytes,0,bytes.Length); output.Flush();
    }
    // Count-only diagnostic: stage and status tokens plus counters for every probed root.
    // No coordinate, handle, pid, key or text ever reaches this output.
    public static string DescribeReport(List<Target> targets,int rowCount,int rootCount) {
        var rows=new List<string>();
        foreach (var target in targets) rows.Add(target.Counters.Describe(target.Finalized));
        return "{\"mode\":\"msaa-report\",\"rows\":"+rowCount+",\"roots\":"+rootCount+
            ",\"targets\":["+String.Join(",",rows.ToArray())+"]}";
    }
    public static void WriteReport(Stream output,List<Target> targets,int rowCount,int rootCount) {
        RunJobs(targets,true);
        string json=DescribeReport(targets,rowCount,rootCount);
        byte[] bytes=Encoding.UTF8.GetBytes(json);
        if (bytes.Length>WindowRegionGeometry.MaxPayloadBytes) bytes=Encoding.UTF8.GetBytes("{\"mode\":\"msaa-report\",\"truncated\":true}");
        output.Write(bytes,0,bytes.Length); output.Flush();
    }
}

// Counters of one region probe. Only counts, stages and error identity: never a coordinate,
// a handle, a title or any text. The probe thread updates it under a short lock that is never
// held across a UI Automation call.
class RegionStats {
    readonly object gate=new object();
    int visited, candidates; bool finished; string stage="running"; string errorType=""; int hresult;
    public void Visited() { Interlocked.Increment(ref visited); }
    public void Candidate() { Interlocked.Increment(ref candidates); }
    // The first stage that is not "running" wins, so the deepest leaf does not overwrite the real reason.
    public void Stage(string value) { lock (gate) { if (stage=="running") stage=value; } }
    public void Fail(string value, Exception error) {
        lock (gate) {
            if (errorType=="") {
                errorType=error.GetType().Name;
                try { hresult=Marshal.GetHRForException(error); } catch { hresult=0; }
            }
            if (stage=="running") stage=value;
        }
    }
    public void Finished() { lock (gate) { finished=true; } }
    public void Budget() { lock (gate) { if (!finished) stage="budget"; } }
    public RegionStatsView View() {
        lock (gate) { return new RegionStatsView {Visited=visited,Candidates=candidates,Finished=finished,Stage=stage,ErrorType=errorType,HResult=hresult}; }
    }
}
class RegionStatsView {
    public int Visited, Candidates, HResult;
    public bool Finished;
    public string Stage="", ErrorType="";
}

// Per-root view of one collection pass. Counts, stages and error identity only.
class WindowRegionRootView {
    public int Ordinal, ChildValid;
    public bool Blocked, HasClient;
    public RegionStatsView Uia=new RegionStatsView();
}
// Pure report serialiser: counters only. It can never emit a coordinate, a handle, a pid,
// a title, a class name, text or pixels, because it only has counters to emit.
class WindowRegionReport {
    public static string Build(List<WindowRegionRootView> roots, int probedRoots, long collectMs, long elapsedMs) {
        var parts=new List<string>();
        int childTotal=0, visitedTotal=0, candidateTotal=0;
        foreach (var root in roots) {
            childTotal+=root.ChildValid; visitedTotal+=root.Uia.Visited; candidateTotal+=root.Uia.Candidates;
            parts.Add("{\"ordinal\":"+root.Ordinal
                +",\"blocked\":"+(root.Blocked?"true":"false")
                +",\"hasClient\":"+(root.HasClient?"true":"false")
                +",\"childValid\":"+root.ChildValid
                +",\"uiaVisited\":"+root.Uia.Visited+",\"uiaCandidates\":"+root.Uia.Candidates
                +",\"uiaFinished\":"+(root.Uia.Finished?"true":"false")
                +",\"uiaStage\":\""+root.Uia.Stage+"\""
                +",\"uiaErrorType\":\""+root.Uia.ErrorType+"\""
                +",\"uiaHResult\":"+root.Uia.HResult+"}");
        }
        return "{\"elapsedMs\":"+elapsedMs
            +",\"collectMs\":"+collectMs
            +",\"windows\":"+roots.Count
            +",\"probedRoots\":"+probedRoots
            +",\"childValidTotal\":"+childTotal
            +",\"uiaVisitedTotal\":"+visitedTotal
            +",\"uiaCandidatesTotal\":"+candidateTotal
            +",\"roots\":["+String.Join(",",parts.ToArray())+"]}";
    }
}

// A bounded background source of element rectangles. The publisher never calls into it.
interface IRegionSource {
    void Start();
    bool TryComplete(int timeoutMs, out List<Rect> rects);
    RegionStats Stats { get; }
}

// Rectangles collected by a worker thread, published under a short lock.
class RectBuffer {
    readonly object gate=new object();
    readonly List<Rect> rects=new List<Rect>();
    public void Add(Rect rect) { lock (gate) { rects.Add(rect); } }
    public List<Rect> Snapshot() { lock (gate) { return new List<Rect>(rects); } }
}

// Runs one probe on a background thread. The thread is a background thread, every failure is
// swallowed and the publisher only ever reads the buffer after a bounded wait.
class WorkerRegionSource : IRegionSource {
    readonly Thread worker; readonly RectBuffer buffer; readonly RegionStats stats;
    public WorkerRegionSource(Action<RectBuffer, RegionStats> body) {
        buffer=new RectBuffer(); stats=new RegionStats();
        worker=new Thread(delegate() { try { body(buffer,stats); } catch (Exception error) { stats.Fail("probe-error",error); } });
        worker.IsBackground=true;
        worker.Name="window-region-probe";
    }
    public RegionStats Stats { get { return stats; } }
    public void Start() { worker.Start(); }
    public bool TryComplete(int timeoutMs, out List<Rect> rects) {
        bool finished=false;
        try { finished=worker.Join(timeoutMs); } catch { finished=false; }
        rects=buffer.Snapshot();
        if (finished) stats.Finished(); else stats.Budget();
        return finished;
    }
}

// Publishes whatever the probes produced into the rows, inside a hard total budget.
class WindowRegionPublisher {
    public const int MaxProbes = 2;
    public const int BudgetMs = 350;
    // Which eligible roots receive detail work. The foreground root comes first; the rest are
    // filled by largest client area (ties keep the Z order). This only selects roots: row order
    // and occlusion semantics never change, and an explicit list replaces the choice entirely.
    public static List<int> SelectProbeRoots(List<WindowRegionGeometry.Row> rows, int foregroundIndex, List<int> explicitIndices) {
        var result=new List<int>();
        if (rows==null) return result;
        if (explicitIndices!=null && explicitIndices.Count>0) {
            foreach (var index in explicitIndices) {
                if (!Eligible(rows,index) || result.Contains(index)) continue;
                result.Add(index);
                if (result.Count>=MaxProbes) break;
            }
            return result;
        }
        if (Eligible(rows,foregroundIndex)) result.Add(foregroundIndex);
        var remaining=new List<int>();
        for (int i=0;i<rows.Count;i++) if (Eligible(rows,i) && !result.Contains(i)) remaining.Add(i);
        remaining.Sort(delegate(int a,int b) {
            long areaA=ClientArea(rows[a]), areaB=ClientArea(rows[b]);
            if (areaA!=areaB) return areaB.CompareTo(areaA);
            return a.CompareTo(b);
        });
        foreach (var index in remaining) {
            if (result.Count>=MaxProbes) break;
            result.Add(index);
        }
        return result;
    }
    static bool Eligible(List<WindowRegionGeometry.Row> rows, int index) {
        return index>=0 && index<rows.Count && !rows[index].Blocked && rows[index].HasClient;
    }
    static long ClientArea(WindowRegionGeometry.Row row) {
        if (!row.HasClient) return 0;
        long width=(long)row.Client.Right-row.Client.Left, height=(long)row.Client.Bottom-row.Client.Top;
        if (width<=0 || height<=0) return 0;
        return width*height;
    }
    public static void Publish(List<WindowRegionGeometry.Row> rows, List<KeyValuePair<int, IRegionSource>> sources, int budgetMs) {
        if (sources==null || sources.Count==0) return;
        foreach (var pair in sources) { try { pair.Value.Start(); } catch { /* ignore a probe that cannot start */ } }
        int slice=Math.Max(1,budgetMs/sources.Count);
        foreach (var pair in sources) {
            if (pair.Key<0 || pair.Key>=rows.Count) continue;
            List<Rect> rects;
            try { pair.Value.TryComplete(slice,out rects); } catch { rects=new List<Rect>(); }
            if (rects==null || rects.Count==0) continue;
            var row=rows[pair.Key];
            var container=row.Container;
            var normalized=new List<Rect>();
            foreach (var raw in rects) { Rect ok; if (WindowRegionGeometry.TryNormalize(raw,container,out ok)) normalized.Add(ok); }
            WindowRegionGeometry.Merge(normalized,container,row.Regions);
        }
    }
}

// In-memory self-test for the window-region path: synthetic data only, no desktop reads,
// no window enumeration and no UI Automation calls.
class WindowRegionSelfTest {
    public static int Run(Stream output) {
        var startedAt=DateTime.UtcNow;
        var failures=new List<string>(); int checks=0;
        Action<string,bool> check=delegate(string name,bool ok) { checks++; if (!ok) failures.Add(name); };
        var container=new Rect {Left=0,Top=0,Right=100,Bottom=100};
        Rect clipped;
        check("clip", WindowRegionGeometry.TryNormalize(new Rect{Left=-20,Top=10,Right=40,Bottom=60},container,out clipped)
            && clipped.Left==0 && clipped.Top==10 && clipped.Right==40 && clipped.Bottom==60);
        Rect tiny;
        check("min-size", !WindowRegionGeometry.TryNormalize(new Rect{Left=0,Top=0,Right=7,Bottom=7},container,out tiny)
            && WindowRegionGeometry.TryNormalize(new Rect{Left=0,Top=0,Right=8,Bottom=8},container,out tiny));
        // Extreme and reversed coordinates must not overflow into a bogus rectangle.
        var wide=new Rect{Left=-10000,Top=0,Right=10000,Bottom=100};
        Rect extreme;
        check("overflow-rejected", !WindowRegionGeometry.TryNormalize(new Rect{Left=int.MinValue,Top=0,Right=int.MinValue+100,Bottom=100},wide,out extreme));
        check("extreme-clipped", WindowRegionGeometry.TryNormalize(new Rect{Left=int.MinValue,Top=int.MinValue,Right=int.MaxValue,Bottom=int.MaxValue},wide,out extreme)
            && extreme.Left==-10000 && extreme.Top==0 && extreme.Right==10000 && extreme.Bottom==100);
        check("reversed-rejected", !WindowRegionGeometry.TryNormalize(new Rect{Left=80,Top=80,Right=20,Bottom=20},container,out extreme));
        var merged=new List<Rect>();
        WindowRegionGeometry.Merge(new List<Rect>{
            new Rect{Left=0,Top=0,Right=100,Bottom=100},
            new Rect{Left=10,Top=10,Right=50,Bottom=50},
            new Rect{Left=10,Top=10,Right=50,Bottom=50}},container,merged);
        check("dedupe", merged.Count==1);
        var many=new List<Rect>();
        for (int i=0;i<200;i++) many.Add(new Rect{Left=i,Top=0,Right=i+4,Bottom=4});
        var capped=new List<Rect>();
        WindowRegionGeometry.Merge(many,container,capped);
        check("per-row-cap", capped.Count==WindowRegionGeometry.MaxRegionsPerRow);
        var rows=new List<WindowRegionGeometry.Row>();
        for (int r=0;r<3;r++) {
            var row=new WindowRegionGeometry.Row(); row.Bounds=container; row.HasClient=true; row.Client=container;
            for (int i=0;i<WindowRegionGeometry.MaxRegionsPerRow;i++) row.Regions.Add(new Rect{Left=0,Top=0,Right=8+i,Bottom=8});
            rows.Add(row);
        }
        WindowRegionGeometry.ApplyGlobalCap(rows);
        int total=0; foreach (var row in rows) total+=row.Regions.Count;
        check("global-cap", total<=WindowRegionGeometry.MaxRegionsTotal);
        var blocked=new WindowRegionGeometry.Row(); blocked.Bounds=container; blocked.Blocked=true;
        blocked.NativeKey="0000007b:00000001:000000000000002a"; blocked.DetailRoot=true;
        blocked.Regions.Add(new Rect{Left=1,Top=1,Right=20,Bottom=20});
        check("blocked-no-regions", !WindowRegionGeometry.RowJson(blocked,true).Contains("regions"));
        check("blocked-no-private-key", !WindowRegionGeometry.SerializeSnapshot(new List<WindowRegionGeometry.Row>{blocked}).Contains("nativeKey"));
        var keyed=new WindowRegionGeometry.Row {Bounds=container,HasClient=true,Client=container,
            NativeKey="0000007b:00000001:000000000000002a",DetailRoot=true};
        string keyedJson=WindowRegionGeometry.SerializeSnapshot(new List<WindowRegionGeometry.Row>{keyed});
        check("snapshot-private-root-key", keyedJson.Contains("\"nativeKey\":\"0000007b:00000001:000000000000002a\"") && keyedJson.Contains("\"detailRoot\":true"));
        check("msaa-state-visible", MsaaWindowRegionQuery.IsVisibleState(0));
        check("msaa-state-invisible", !MsaaWindowRegionQuery.IsVisibleState(0x00008000));
        check("msaa-state-offscreen", !MsaaWindowRegionQuery.IsVisibleState(0x00010000));
        check("msaa-control-role", MsaaWindowRegionQuery.IsCandidateRole(0x2B));
        check("msaa-text-control-role", MsaaWindowRegionQuery.IsCandidateRole(0x2A));
        check("msaa-static-text-label", !MsaaWindowRegionQuery.IsCandidateRole(0x29));
        // Role policy: window/client/document/static text are never selectable; pane and grouping
        // only count when their rectangle is a proper subrectangle of the client area.
        check("msaa-blocked-roles", MsaaWindowRegionQuery.IsBlockedRole(0x09) && MsaaWindowRegionQuery.IsBlockedRole(0x0A) &&
            MsaaWindowRegionQuery.IsBlockedRole(0x0F) && MsaaWindowRegionQuery.IsBlockedRole(0x29));
        check("msaa-container-roles", MsaaWindowRegionQuery.IsContainerRole(0x10) && MsaaWindowRegionQuery.IsContainerRole(0x14) &&
            !MsaaWindowRegionQuery.IsCandidateRole(0x10) && !MsaaWindowRegionQuery.IsCandidateRole(0x14));
        check("msaa-strict-subrectangle", MsaaWindowRegionQuery.IsStrictSubrectangle(new Rect{Left=10,Top=10,Right=40,Bottom=40},container) &&
            !MsaaWindowRegionQuery.IsStrictSubrectangle(container,container) &&
            !MsaaWindowRegionQuery.IsStrictSubrectangle(new Rect{Left=0,Top=0,Right=120,Bottom=120},container) &&
            MsaaWindowRegionQuery.IsStrictSubrectangle(new Rect{Left=0,Top=0,Right=100,Bottom=50},container));
        // The merge drops a rectangle that is exactly the container: a full-client container is
        // the fallback, not a candidate.
        var exactClient=new List<Rect>();
        WindowRegionGeometry.Merge(new List<Rect>{container},container,exactClient);
        check("merge-rejects-exact-client", exactClient.Count==0);
        var properChild=new List<Rect>();
        WindowRegionGeometry.Merge(new List<Rect>{new Rect{Left=10,Top=10,Right=40,Bottom=40}},container,properChild);
        check("merge-keeps-proper-child", properChild.Count==1);
        // Finalized-only serialization: an unfinished root must never reach the output.
        var finalTarget=new MsaaWindowRegionQuery.Target {NativeKey="0000007b:00000001:000000000000002a",Bounds=container,Client=container,Finalized=true};
        finalTarget.Regions.Add(new Rect{Left=0,Top=0,Right=20,Bottom=20});
        var pendingTarget=new MsaaWindowRegionQuery.Target {NativeKey="0000007b:00000002:000000000000002b",Bounds=container,Client=container};
        pendingTarget.Regions.Add(new Rect{Left=0,Top=0,Right=30,Bottom=30});
        string finalJson=MsaaWindowRegionQuery.BuildJson(new List<MsaaWindowRegionQuery.Target>{finalTarget,pendingTarget});
        check("finalized-only-serialization", finalJson.Contains("000000000000002a") && !finalJson.Contains("000000000000002b"));
        string msaaReportJson=MsaaWindowRegionQuery.DescribeReport(new List<MsaaWindowRegionQuery.Target>{finalTarget,pendingTarget},5,2);
        check("report-no-identifying-data", !msaaReportJson.Contains("nativeKey") && !msaaReportJson.Contains("bounds") &&
            !msaaReportJson.Contains("client") && !msaaReportJson.Contains("0000007b"));
        check("report-counts-only", msaaReportJson.Contains("\"rows\":5") && msaaReportJson.Contains("\"roots\":2") &&
            msaaReportJson.Contains("\"stage\":\"queued\"") && msaaReportJson.Contains("\"finalized\":true") &&
            msaaReportJson.Contains("\"finalized\":false"));
        string bogusStatus;
        var bogusTarget=new MsaaWindowRegionQuery.Target {NativeKey="0000007b:00000001:000000000000002a",Pid=123,Tid=1,
            RawHwnd=42,Hwnd=new IntPtr(42),Bounds=container,Client=container};
        check("validate-invalid-window", !MsaaWindowRegionQuery.ValidateRoot(bogusTarget,out bogusStatus) && bogusStatus=="invalid-window");
        // The experimental UIA panel probe counts useful interior pieces without leaking geometry.
        int probeNormalized,probeDropped,probeDistinct,probeUseful,probeNearFull,probeTiny,probeSmall,probePanel;
        UiaPanelProbe.Classify(new List<Rect>{
            container,                                                  // the whole client: not useful
            new Rect{Left=0,Top=0,Right=50,Bottom=50},                  // a quarter of the client: a panel
            new Rect{Left=0,Top=0,Right=50,Bottom=50},                  // a duplicate of the same piece
            new Rect{Left=0,Top=0,Right=1,Bottom=1},                    // too small to survive normalization
        },container,out probeNormalized,out probeDropped,out probeDistinct,out probeUseful,out probeNearFull,
        out probeTiny,out probeSmall,out probePanel);
        check("uia-probe-classifies", probeDistinct==2 && probeUseful==1 && probeNearFull==1 && probePanel==1);
        check("uia-probe-drops-tiny", probeDropped>=1);
        var heavy=new List<WindowRegionGeometry.Row>();
        for (int r=0;r<60;r++) {
            var row=new WindowRegionGeometry.Row(); row.Bounds=container; row.HasClient=true; row.Client=container;
            for (int i=0;i<WindowRegionGeometry.MaxRegionsPerRow;i++) row.Regions.Add(new Rect{Left=0,Top=0,Right=8,Bottom=8});
            heavy.Add(row);
        }
        string payload=WindowRegionGeometry.Serialize(heavy);
        check("payload-budget", Encoding.UTF8.GetByteCount(payload)<=WindowRegionGeometry.MaxPayloadBytes);
        check("payload-keeps-geometry", payload.Contains("\"bounds\"") && payload.Contains("\"client\""));
        // A probe that never finishes may cost regions, never the geometry, and never the budget.
        var stalledRows=new List<WindowRegionGeometry.Row>();
        var stalled=new WindowRegionGeometry.Row(); stalled.Bounds=container; stalled.HasClient=true; stalled.Client=container;
        stalledRows.Add(stalled);
        var sources=new List<KeyValuePair<int, IRegionSource>>();
        sources.Add(new KeyValuePair<int, IRegionSource>(0,new WorkerRegionSource(delegate(RectBuffer buffer, RegionStats stats) { Thread.Sleep(Timeout.Infinite); })));
        var started=DateTime.UtcNow;
        WindowRegionPublisher.Publish(stalledRows,sources,WindowRegionPublisher.BudgetMs);
        double elapsed=(DateTime.UtcNow-started).TotalMilliseconds;
        check("stalled-source", elapsed<2000 && stalledRows[0].Regions.Count==0 && stalledRows[0].HasClient);
        // Root selection for the UI Automation probes: foreground first, then the largest client
        // area, with an explicit list replacing the choice.
        var pick=new List<WindowRegionGeometry.Row>();
        Action<int,int,int> makeRow=delegate(int index,int width,int height) {
            var row=new WindowRegionGeometry.Row();
            row.Bounds=new Rect {Left=0,Top=0,Right=width,Bottom=height};
            row.HasClient=true; row.Client=row.Bounds;
            while (pick.Count<=index) pick.Add(new WindowRegionGeometry.Row {Bounds=row.Bounds});
            pick[index]=row;
        };
        makeRow(0,100,100); makeRow(1,200,200); makeRow(2,300,300);
        var selection=WindowRegionPublisher.SelectProbeRoots(pick,2,null);
        check("select-foreground-first", selection.Count==2 && selection[0]==2 && selection[1]==1);
        pick[1].Blocked=true;
        selection=WindowRegionPublisher.SelectProbeRoots(pick,1,null);
        check("select-blocked-foreground", selection.Count==2 && selection[0]==2 && selection[1]==0);
        selection=WindowRegionPublisher.SelectProbeRoots(pick,-1,null);
        check("select-no-foreground", selection.Count==2 && selection[0]==2 && selection[1]==0);
        selection=WindowRegionPublisher.SelectProbeRoots(pick,2,new List<int> {0});
        check("select-explicit", selection.Count==1 && selection[0]==0);
        selection=WindowRegionPublisher.SelectProbeRoots(pick,2,new List<int> {1});
        check("select-explicit-ineligible", selection.Count==0);
        selection=WindowRegionPublisher.SelectProbeRoots(pick,2,new List<int> {0,2,0});
        check("select-explicit-unique", selection.Count==2 && selection[0]==0 && selection[1]==2);
        check("select-max-probes", WindowRegionPublisher.SelectProbeRoots(pick,-1,null).Count<=WindowRegionPublisher.MaxProbes);
        // The diagnostic report must stay counters only: no coordinate, handle, pid, title or text.
        var views=new List<WindowRegionRootView>();
        for (int i=0;i<3;i++) {
            var view=new WindowRegionRootView {Ordinal=i,Blocked=(i==0),HasClient=(i>0),ChildValid=i*2,
                Uia=new RegionStatsView {Visited=10+i,Candidates=i,Finished=(i==1),Stage=i==1?"ok":"not-probed",
                    ErrorType=i==2?"UnauthorizedAccessException":"",HResult=i==2?unchecked((int)0x80070005):0}};
            views.Add(view);
        }
        string reportJson=WindowRegionReport.Build(views,2,11,22);
        foreach (var forbidden in new string[] {"bounds","client","regions","x","y","width","height","left","top","right","bottom",
            "name","title","text","pid","hwnd","handle","class","value","label","pixel"}) {
            check("report-no-"+forbidden, !reportJson.Contains("\""+forbidden+"\""));
        }
        check("report-has-counters", reportJson.Contains("\"uiaVisited\":10") && reportJson.Contains("\"uiaHResult\":-2147024891")
            && reportJson.Contains("\"uiaStage\":\"ok\""));
        if (failures.Count>0) { Console.Error.WriteLine("window-regions-self-test: "+String.Join(",",failures.ToArray())); return 1; }
        byte[] report=Encoding.UTF8.GetBytes("{\"ok\":true,\"checks\":"+checks+",\"stalledMs\":"+((long)elapsed)
            +",\"totalMs\":"+((long)(DateTime.UtcNow-startedAt).TotalMilliseconds)+"}");
        output.Write(report,0,report.Length); output.Flush();
        return 0;
    }
}

// UI Automation geometry probe. It lives in its own class so no UIA type appears in the WGC
// capture class, and it is only reached inside the window-region branch (JIT on demand).
// Experimental only (not wired into the live query): one UIA geometry probe on a single base
// row, counted only. It reuses the same geometry-only UIA walk and the same normalization as
// the production helpers, and it reports how many DISTINCT normalized rectangles are actually
// useful interior pieces (at most half the client area) instead of near-full containers.
class UiaPanelProbe {
    // Size buckets relative to the client area: counts only, no geometry leaves this helper.
    public const int TinyPercent=1, SmallPercent=10, UsefulPercent=50;
    public static void Classify(List<Rect> raw,Rect container,out int normalized,out int dropped,
        out int distinct,out int useful,out int nearFull,out int tiny,out int small,out int panel) {
        var seen=new Dictionary<string,Rect>();
        normalized=0; dropped=0;
        foreach (var rect in raw) {
            Rect box;
            if (!WindowRegionGeometry.TryNormalize(rect,container,out box)) { dropped++; continue; }
            normalized++;
            string key=box.Left+","+box.Top+","+(box.Right-box.Left)+","+(box.Bottom-box.Top);
            if (!seen.ContainsKey(key)) seen[key]=box;
        }
        distinct=seen.Count; useful=0; nearFull=0; tiny=0; small=0; panel=0;
        long clientArea=(long)(container.Right-container.Left)*(container.Bottom-container.Top);
        if (clientArea<=0) return;
        foreach (var box in seen.Values) {
            long area=(long)(box.Right-box.Left)*(box.Bottom-box.Top);
            if (area*2>clientArea) { nearFull++; continue; }
            useful++;
            if (area*100<=clientArea*TinyPercent) tiny++;
            else if (area*100<=clientArea*SmallPercent) small++;
            else panel++;
        }
    }
    public static string Build(IntPtr hwnd,Rect container,int budgetMs,out long elapsedMs) {
        var timer=Stopwatch.StartNew();
        var source=UiaRegionProbe.Create(hwnd);
        source.Start();
        List<Rect> raw;
        // The existing timeout semantics: a bounded wait, then whatever the worker produced.
        // A false result means a partial snapshot, not a finished traversal.
        bool finished=source.TryComplete(budgetMs,out raw);
        elapsedMs=(long)timer.ElapsedMilliseconds;
        var stats=source.Stats.View();
        int normalized,dropped,distinct,useful,nearFull,tiny,small,panel;
        Classify(raw,container,out normalized,out dropped,out distinct,out useful,out nearFull,out tiny,out small,out panel);
        return "{\"mode\":\"uia-panel-probe\",\"finished\":"+(finished?"true":"false")
            +",\"stage\":\""+stats.Stage+"\""
            +",\"errorType\":\""+stats.ErrorType+"\""
            +",\"hResult\":"+stats.HResult
            +",\"visited\":"+stats.Visited
            +",\"candidatesRaw\":"+stats.Candidates
            +",\"rawRects\":"+raw.Count
            +",\"normalized\":"+normalized
            +",\"dropped\":"+dropped
            +",\"distinctNormalized\":"+distinct
            +",\"usefulInterior\":"+useful
            +",\"nearFull\":"+nearFull
            +",\"tiny\":"+tiny
            +",\"small\":"+small
            +",\"panel\":"+panel
            +",\"budgetMs\":"+budgetMs
            +",\"elapsedMs\":"+elapsedMs+"}";
    }
}
class UiaRegionProbe {
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    public const int MaxVisits = 512;
    public const int MaxDepth = 32;
    public static IRegionSource Create(IntPtr hwnd) {
        return new WorkerRegionSource(delegate(RectBuffer buffer, RegionStats stats) { Walk(hwnd,buffer,stats); });
    }
    static void Walk(IntPtr hwnd, RectBuffer buffer, RegionStats stats) {
        IntPtr previous=SetThreadDpiAwarenessContext(new IntPtr(-4));
        try {
            var request=new CacheRequest();
            request.Add(AutomationElement.BoundingRectangleProperty);
            request.Add(AutomationElement.IsOffscreenProperty);
            request.Add(AutomationElement.ControlTypeProperty);
            request.TreeScope=TreeScope.Element;
            AutomationElement root;
            try { root=AutomationElement.FromHandle(hwnd); }
            catch (Exception error) { stats.Fail("root-failed",error); return; }
            if (root==null) { stats.Stage("no-root"); return; }
            var walker=TreeWalker.ControlViewWalker;
            var visits=new int[1];
            WalkChildren(walker,root,request,buffer,stats,0,visits);
            if (visits[0]==0) stats.Stage("no-children");
            else if (stats.View().Stage=="running") stats.Stage("ok");
        } catch (Exception error) { stats.Fail("walk-failed",error); }
        finally { SetThreadDpiAwarenessContext(previous); }
    }
    static void WalkChildren(TreeWalker walker, AutomationElement parent, CacheRequest request, RectBuffer buffer, RegionStats stats, int depth, int[] visits) {
        if (depth>MaxDepth) { stats.Stage("depth-limit"); return; }
        if (visits[0]>=MaxVisits) { stats.Stage("visit-limit"); return; }
        AutomationElement child;
        try { child=walker.GetFirstChild(parent); } catch (Exception error) { stats.Fail("child-failed",error); return; }
        while (child!=null) {
            if (visits[0]>=MaxVisits) { stats.Stage("visit-limit"); return; }
            visits[0]++; stats.Visited();
            AutomationElement cached=null;
            try { cached=child.GetUpdatedCache(request); } catch (Exception error) { stats.Fail("cache-failed",error); }
            if (cached!=null) ReadCached(cached,buffer,stats);
            WalkChildren(walker,child,request,buffer,stats,depth+1,visits);
            AutomationElement sibling;
            try { sibling=walker.GetNextSibling(child); } catch (Exception error) { stats.Fail("sibling-failed",error); return; }
            child=sibling;
        }
    }
    // Each cached property is read on its own: one unsupported property must not drop the element.
    static void ReadCached(AutomationElement cached, RectBuffer buffer, RegionStats stats) {
        bool offscreen=false, haveOffscreen=false;
        try { offscreen=cached.Cached.IsOffscreen; haveOffscreen=true; } catch (Exception error) { stats.Fail("cache-property-failed",error); }
        ControlType type=ControlType.Custom; bool haveType=false;
        try { type=cached.Cached.ControlType; haveType=true; } catch (Exception error) { stats.Fail("cache-property-failed",error); }
        System.Windows.Rect box=default(System.Windows.Rect); bool haveBox=false;
        try { box=cached.Cached.BoundingRectangle; haveBox=true; } catch (Exception error) { stats.Fail("cache-property-failed",error); }
        if (!haveBox) { stats.Stage("cache-unavailable"); return; }
        if (haveOffscreen && offscreen) return;
        if (haveType && type==ControlType.Text) return;
        double left=box.Left, top=box.Top, right=box.Right, bottom=box.Bottom;
        if (double.IsNaN(left) || double.IsNaN(top) || double.IsNaN(right) || double.IsNaN(bottom) ||
            double.IsInfinity(left) || double.IsInfinity(top) || double.IsInfinity(right) || double.IsInfinity(bottom)) {
            stats.Stage("bad-geometry"); return;
        }
        try {
            // checked conversions reject a bad value instead of poisoning the whole payload.
            int il=checked((int)Math.Floor(left)), it=checked((int)Math.Floor(top));
            int ir=checked((int)Math.Ceiling(right)), ib=checked((int)Math.Ceiling(bottom));
            if (ir-il>=WindowRegionGeometry.MinSize && ib-it>=WindowRegionGeometry.MinSize) {
                buffer.Add(new Rect {Left=il,Top=it,Right=ir,Bottom=ib});
                stats.Candidate();
            }
        } catch (Exception error) { stats.Fail("geometry-failed",error); }
    }
}

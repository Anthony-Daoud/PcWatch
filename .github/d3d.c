// Draws an empty window at a chosen speed. Every 50th frame takes 60 ms longer, like a stutter.
#define COBJMACROS
#define INITGUID
#include <windows.h>
#include <d3d11.h>
#include <mmsystem.h>
#include <stdio.h>
#include <stdlib.h>
int main(int c, char **v) {
  int fps = atoi(v[1]), secs = atoi(v[2]);
  timeBeginPeriod(1);
  HWND w = CreateWindowA("STATIC", "frames", WS_POPUP | WS_VISIBLE, 900, 500, 64, 64, 0, 0, 0, 0);
  DXGI_SWAP_CHAIN_DESC d = {0};
  d.BufferCount = 1; d.BufferDesc.Format = DXGI_FORMAT_R8G8B8A8_UNORM; d.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
  d.OutputWindow = w; d.SampleDesc.Count = 1; d.Windowed = TRUE;
  IDXGISwapChain *s; ID3D11Device *dev; ID3D11DeviceContext *x;
  HRESULT h = D3D11CreateDeviceAndSwapChain(0, D3D_DRIVER_TYPE_WARP, 0, 0, 0, 0, D3D11_SDK_VERSION, &d, &s, &dev, 0, &x);
  if (h) { printf("d3d failed %lx\n", h); return 1; }
  LARGE_INTEGER f, t, t0; QueryPerformanceFrequency(&f); QueryPerformanceCounter(&t0);
  double next = 0, now = 0; int n = 0; MSG m;
  while (now < secs) {
    while (PeekMessageA(&m, 0, 0, 0, PM_REMOVE)) DispatchMessageA(&m);
    IDXGISwapChain_Present(s, 0, 0); n++;
    next += 1.0 / fps + (n % 50 == 0 ? 0.06 : 0);
    do { QueryPerformanceCounter(&t); now = (double)(t.QuadPart - t0.QuadPart) / f.QuadPart; if (next - now > 0.002) Sleep(1); } while (now < next);
  }
  FILE *o = fopen("d3d.txt", "w"); fprintf(o, "%.1f", n / now); fclose(o);
  return 0;
}

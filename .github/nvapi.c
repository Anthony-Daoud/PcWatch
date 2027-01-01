// Stand-in for NVIDIA's NVAPI: one card at 1025 mV.
#define X __declspec(dllexport)
typedef struct { unsigned version, flags, a[8], uv, b[8]; } V;
static int init(void) { return 0; }
static int list(void **h, unsigned *n) { h[0] = (void *)0x55; *n = 1; return 0; }
static int volt(void *h, V *v) { if (h != (void *)0x55 || v->version != (sizeof(V) | 1 << 16) || sizeof(V) != 76) return -9; v->uv = 1025000; return 0; }
X void *nvapi_QueryInterface(unsigned id) { return id == 0x0150E828 ? (void *)init : id == 0xE5AC921F ? (void *)list : id == 0x465F9BCF ? (void *)volt : 0; }

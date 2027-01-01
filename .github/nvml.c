// Stand-in for the NVIDIA driver library: one card at 87%, 66 C, 6 of 8 GB.
#define X __declspec(dllexport)
typedef struct { unsigned gpu, memory; } U;
typedef struct { unsigned long long total, free, used; } M;
static int up = 0;
X int nvmlInit_v2(void) { up++; return 0; }
X int nvmlShutdown(void) { up--; return 0; }
X int nvmlDeviceGetCount_v2(unsigned *n) { if (!up) return 1; *n = 1; return 0; }
X int nvmlDeviceGetHandleByIndex_v2(unsigned i, void **d) { *d = (void *)0x1234; return i != 0; }
X int nvmlDeviceGetUtilizationRates(void *d, U *u) { if (d != (void *)0x1234) return 2; u->gpu = 87; u->memory = 40; return 0; }
X int nvmlDeviceGetTemperature(void *d, int sensor, unsigned *t) { if (d != (void *)0x1234 || sensor) return 2; *t = 66; return 0; }
X int nvmlDeviceGetMemoryInfo(void *d, M *m) { if (d != (void *)0x1234) return 2; m->total = 8ull << 30; m->used = 6ull << 30; m->free = 2ull << 30; return 0; }
X int nvmlDeviceGetPowerUsage(void *d, unsigned *mw) { if (d != (void *)0x1234) return 2; *mw = 141300; return 0; }

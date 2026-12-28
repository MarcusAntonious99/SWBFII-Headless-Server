/* dinput8.dll for BattlefrontII.exe: lets the dedicated server run without 3D
 * rendering, and adds a remote console that listens on this machine only.
 *
 * The game imports DirectInput8Create from dinput8.dll, so Windows and Wine
 * load this file from the game's folder. Nothing on disk is changed.
 *
 * The /norender crash and its cure were found by afrowebster:
 * https://github.com/afrowebster/Battlefront-II-2005-1.1-GoG-Steam-version-Tailscale-LAN
 *
 * Environment:
 *   SWBF_RCON_PORT   TCP port on 127.0.0.1; no remote console without it
 *   SWBF_LAN_IP      address the game should take for this machine's own
 *   SWBF_JOIN_FROM   who may join: lan, tailscale (the default) or anyone
 *   SWBF_PLUGIN_LOG  log file (Windows or Unix path)
 */
#include "plugin.h"

#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static CRITICAL_SECTION log_lock;
static FILE *log_file;

void log_line(const char *fmt, ...)
{
    if (!log_file)
        return;
    va_list ap;
    EnterCriticalSection(&log_lock);
    va_start(ap, fmt);
    vfprintf(log_file, fmt, ap);
    va_end(ap);
    fputc('\n', log_file);
    fflush(log_file);
    LeaveCriticalSection(&log_lock);
}

static void open_log(void)
{
    char path[MAX_PATH], unix_path[MAX_PATH + 2];
    InitializeCriticalSection(&log_lock);
    if (!GetEnvironmentVariableA("SWBF_PLUGIN_LOG", path, sizeof path))
        return;
    if (path[0] == '/') { /* Wine maps drive Z: to the Unix root */
        snprintf(unix_path, sizeof unix_path, "Z:%s", path);
        log_file = fopen(unix_path, "w");
    } else {
        log_file = fopen(path, "w");
    }
}

/* ---- import table hooks ---- */

/* Replaces every slot of the exe's import table that holds `from`. Matching by
 * address also works for ws2_32, which the game imports by ordinal. */
static int hook_import(const char *dll, const char *name, void *to)
{
    HMODULE mod = GetModuleHandleA(dll);
    void *from = mod ? (void *)GetProcAddress(mod, name) : NULL;
    BYTE *base = (BYTE *)GetModuleHandleA(NULL);
    IMAGE_NT_HEADERS *nt = (IMAGE_NT_HEADERS *)(base + ((IMAGE_DOS_HEADER *)base)->e_lfanew);
    IMAGE_DATA_DIRECTORY dir = nt->OptionalHeader.DataDirectory[IMAGE_DIRECTORY_ENTRY_IMPORT];
    int hits = 0;

    if (from && dir.VirtualAddress) {
        IMAGE_IMPORT_DESCRIPTOR *d = (IMAGE_IMPORT_DESCRIPTOR *)(base + dir.VirtualAddress);
        for (; d->FirstThunk; d++) {
            for (void **slot = (void **)(base + d->FirstThunk); *slot; slot++) {
                DWORD old;
                if (*slot != from || !VirtualProtect(slot, sizeof *slot, PAGE_READWRITE, &old))
                    continue;
                *slot = to;
                VirtualProtect(slot, sizeof *slot, old, &old);
                hits++;
            }
        }
    }
    log_line("hook %s!%s: %d", dll, name, hits);
    return hits;
}

/* With /norender the game passes a stand-in for the 3D device, on which the
 * real function crashes. Accepting the texture as it is needs no device. */
static HRESULT WINAPI check_texture(void *device, UINT *w, UINT *h, UINT *mips, DWORD usage, DWORD *format, DWORD pool)
{
    (void)device, (void)w, (void)h, (void)mips, (void)usage, (void)format, (void)pool;
    return S_OK;
}

static BOOL(WINAPI *real_peek_a)(MSG *, HWND, UINT, UINT, UINT);
static BOOL(WINAPI *real_peek_w)(MSG *, HWND, UINT, UINT, UINT);
static DWORD main_thread;

static void pump(void)
{
    if (GetCurrentThreadId() == main_thread)
        rcon_pump();
}

/* ---- fast map loading ---- */

/* The game reads its map files a few bytes at a time. Around every read it
 * takes and releases semaphores, looks for window messages and asks for the
 * foreground window. Under Wine each of these is a round trip to another
 * process, which made a map load take minutes, and players time out after one.
 * So ask for messages and the window less often while no match is played, and
 * keep the semaphores' counts in here. */

#define PEEK_MS 5
#define FOREGROUND_MS 50

/* 1 if the main thread may skip a call it last made at *last, while loading. */
static int skip(DWORD *last, DWORD ms)
{
    DWORD now = GetTickCount();
    if (GetCurrentThreadId() != main_thread || game_steps() > 0)
        return 0;
    if (now - *last < ms)
        return 1;
    *last = now;
    return 0;
}

static BOOL WINAPI peek_a(MSG *m, HWND w, UINT lo, UINT hi, UINT remove)
{
    static DWORD last;
    pump(); /* on every call, so the remote console is never held up */
    return skip(&last, PEEK_MS) ? FALSE : real_peek_a(m, w, lo, hi, remove);
}

static BOOL WINAPI peek_w(MSG *m, HWND w, UINT lo, UINT hi, UINT remove)
{
    pump();
    return real_peek_w(m, w, lo, hi, remove);
}

static HWND(WINAPI *real_foreground)(void);

static HWND WINAPI foreground(void)
{
    static DWORD last;
    static HWND w; /* main thread only */
    if (GetCurrentThreadId() != main_thread)
        return real_foreground();
    if (!skip(&last, FOREGROUND_MS))
        w = real_foreground();
    return w;
}

/* The count goes below 0 by one for each thread that waits. Only then is the
 * real semaphore used: it starts at 0 and gets one release per waiting thread,
 * which it keeps if the thread is not there yet, so no wake-up is lost.
 * The game has one place that waits, always without a timeout, and one that
 * releases, always by 1. The handles go nowhere else but to CloseHandle. */
static struct {
    volatile LONG count;
    LONG max; /* 0: not one of ours */
} semaphores[16384]; /* by handle / 4 */

static int semaphore_index(HANDLE h)
{
    UINT_PTR i = (UINT_PTR)h / 4;
    return i < sizeof semaphores / sizeof *semaphores ? (int)i : 0; /* no handle is 0 */
}

static HANDLE WINAPI create_semaphore(SECURITY_ATTRIBUTES *sa, LONG count, LONG max, const char *name)
{
    HANDLE h = name ? NULL : CreateSemaphoreA(sa, 0, MAXLONG, NULL);
    int i = semaphore_index(h);
    if (!i || count < 0 || max < 1 || count > max) {
        if (h)
            CloseHandle(h);
        h = CreateSemaphoreA(sa, count, max, name);
        semaphores[semaphore_index(h)].max = 0;
        return h;
    }
    semaphores[i].count = count; /* also resets a handle value used before */
    semaphores[i].max = max;
    return h;
}

static BOOL WINAPI release_semaphore(HANDLE h, LONG n, LONG *previous)
{
    int i = semaphore_index(h);
    LONG c;
    if (!semaphores[i].max)
        return ReleaseSemaphore(h, n, previous);
    do {
        c = semaphores[i].count;
        if (c >= semaphores[i].max)
            return FALSE; /* full, as the real one answers */
    } while (InterlockedCompareExchange(&semaphores[i].count, c + 1, c) != c);
    return c < 0 ? ReleaseSemaphore(h, 1, NULL) : TRUE;
}

static DWORD WINAPI wait_semaphore(HANDLE h, DWORD ms)
{
    int i = semaphore_index(h);
    if (semaphores[i].max && InterlockedDecrement(&semaphores[i].count) >= 0)
        return WAIT_OBJECT_0;
    return WaitForSingleObject(h, ms);
}

/* The game advertises the first private address of its own host name. On a
 * machine with several networks (Docker adds some) that can be the wrong one. */
static struct hostent *(WINAPI *real_gethostbyname)(const char *);
static struct in_addr lan_ip;

static struct hostent *WINAPI lan_gethostbyname(const char *name)
{
    static char *addrs[2], *aliases[1];
    static struct hostent result;
    static char own[256];

    if (gethostname(own, sizeof own) != 0 || (name && *name && _stricmp(name, own) != 0))
        return real_gethostbyname(name);
    addrs[0] = (char *)&lan_ip;
    result = (struct hostent){.h_name = own, .h_aliases = aliases, .h_addrtype = AF_INET, .h_length = 4, .h_addr_list = addrs};
    return &result;
}

/* ---- crash report ---- */

/* The game catches its own crashes and exits with code 0, so note them here. */
static LONG CALLBACK on_exception(EXCEPTION_POINTERS *e)
{
    static LONG count;
    DWORD code = e->ExceptionRecord->ExceptionCode;
    if ((code == EXCEPTION_ACCESS_VIOLATION || code == EXCEPTION_INT_DIVIDE_BY_ZERO || code == EXCEPTION_BREAKPOINT ||
         code == EXCEPTION_ILLEGAL_INSTRUCTION) && InterlockedIncrement(&count) <= 10) {
        char name[MAX_PATH] = "?";
        HMODULE mod = NULL;
        BYTE *at = e->ExceptionRecord->ExceptionAddress;
        GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS | GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, (char *)at, &mod);
        if (mod)
            GetModuleFileNameA(mod, name, sizeof name);
        log_line("exception %08lx at %s+0x%lx", code, name, (unsigned long)(at - (BYTE *)mod));
    }
    return EXCEPTION_CONTINUE_SEARCH;
}

/* ---- entry points ---- */

static volatile LONG min_players = -1; /* -1: leave the /playercount value alone */

void set_min_players(int n) { min_players = n; }

/* A map that hasn't begun waits for its minimum of players, and until then the
 * game can't change maps either. So lift the minimum when a match is ended,
 * and put it back once the next map is loading, well before that begins. */
static DWORD WINAPI watch(void *arg)
{
    int was_ended = 0, was_steps = 0, lifted = 0;
    LONG set = -1;
    (void)arg;
    for (;;) {
        int ended = game_ended(), steps = game_steps();
        if (ended && !was_ended) {
            game_sides("- -"); /* they were for the match that ended */
            rcon_broadcast("Game has ended");
            lifted = 1;
        }
        if (!ended || (was_steps > 0 && steps == 0))
            lifted = 0;
        was_ended = ended;
        was_steps = steps;

        LONG want = min_players < 0 ? -1 : lifted ? 0 : min_players;
        if (want != set) {
            game_min_players(want);
            set = want;
        }
        Sleep(50);
    }
    return 0;
}

typedef HRESULT(WINAPI *create_fn)(HINSTANCE, DWORD, const void *, void **, void *);

HRESULT WINAPI DirectInput8Create(HINSTANCE inst, DWORD version, const void *iid, void **out, void *outer)
{
    static create_fn real;
    if (!real) {
        char path[MAX_PATH + 16];
        UINT n = GetSystemDirectoryA(path, MAX_PATH);
        strcpy(path + n, "\\dinput8.dll");
        HMODULE mod = LoadLibraryA(path);
        real = mod ? (create_fn)(void *)GetProcAddress(mod, "DirectInput8Create") : NULL;
        if (!real) {
            log_line("can't load the system's dinput8.dll");
            return E_FAIL;
        }
    }
    return real(inst, version, iid, out, outer);
}

BOOL WINAPI DllMain(HINSTANCE inst, DWORD reason, void *reserved)
{
    char v[64];
    (void)reserved;
    if (reason == DLL_PROCESS_DETACH)
        log_line("process exiting");
    if (reason != DLL_PROCESS_ATTACH)
        return TRUE;
    DisableThreadLibraryCalls(inst);
    open_log();
    AddVectoredExceptionHandler(1, on_exception);
    main_thread = GetCurrentThreadId();

    if (strstr(GetCommandLineA(), "/norender"))
        hook_import("d3dx9_43.dll", "D3DXCheckTextureRequirements", check_texture);

    if (GetEnvironmentVariableA("SWBF_LAN_IP", v, sizeof v) && (lan_ip.s_addr = inet_addr(v)) != INADDR_NONE) {
        real_gethostbyname = (void *)GetProcAddress(GetModuleHandleA("ws2_32.dll"), "gethostbyname");
        hook_import("ws2_32.dll", "gethostbyname", lan_gethostbyname);
    }

    if (!GetEnvironmentVariableA("SWBF_RCON_PORT", v, sizeof v))
        return TRUE;
    if (!game_init()) {
        log_line("this build of the game is not supported: no remote console");
        return TRUE;
    }
    HMODULE user = GetModuleHandleA("user32.dll");
    real_peek_a = (void *)GetProcAddress(user, "PeekMessageA");
    real_peek_w = (void *)GetProcAddress(user, "PeekMessageW");
    hook_import("user32.dll", "PeekMessageA", peek_a);
    hook_import("user32.dll", "PeekMessageW", peek_w);
    real_foreground = (void *)GetProcAddress(user, "GetForegroundWindow");
    hook_import("user32.dll", "GetForegroundWindow", foreground);
    hook_import("kernel32.dll", "CreateSemaphoreA", create_semaphore);
    hook_import("kernel32.dll", "ReleaseSemaphore", release_semaphore);
    hook_import("kernel32.dll", "WaitForSingleObject", wait_semaphore);
    rcon_start((unsigned short)atoi(v));
    CloseHandle(CreateThread(NULL, 0, watch, NULL, 0, NULL));
    return TRUE;
}

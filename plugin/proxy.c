/* What both of our dinput8.dll files need, the server's plugin and the players'
 * add-on: a log, hooks in the game's import table, and the way on to Windows'
 * own dinput8.dll. Nothing in here depends on the game's build. */
#include "proxy.h"

#include <stdarg.h>
#include <stdio.h>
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

void open_log(const char *path)
{
    InitializeCriticalSection(&log_lock);
    log_file = fopen(path, "w");
}

int hook_import(const char *dll, const char *name, void *to)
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

typedef HRESULT(WINAPI *create_fn)(HINSTANCE, DWORD, const void *, void **, void *);

HRESULT real_input(HINSTANCE inst, DWORD version, const void *iid, void **out, void *outer)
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

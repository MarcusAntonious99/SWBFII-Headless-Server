#ifndef SWBF_PROXY_H
#define SWBF_PROXY_H

#include <winsock2.h>
#include <windows.h>

void open_log(const char *path);
void log_line(const char *fmt, ...) __attribute__((format(printf, 1, 2)));

/* Replaces every slot of the exe's import table that holds this function, and
 * returns their number. Matching by address also works for ws2_32, which the
 * game imports by ordinal. */
int hook_import(const char *dll, const char *name, void *to);

/* DirectInput8Create of the system's own dinput8.dll. */
HRESULT real_input(HINSTANCE inst, DWORD version, const void *iid, void **out, void *outer);

#endif

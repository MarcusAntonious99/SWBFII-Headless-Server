/* A pretend BattlefrontII.exe: makes the same calls into Windows that the
 * plugin hooks, then runs a message loop like the game's. */
#include <winsock2.h>
#include <windows.h>
#include <stdio.h>

HRESULT WINAPI DirectInput8Create(HINSTANCE, DWORD, const void *, void **, void *);
HRESULT WINAPI D3DXCheckTextureRequirements(void *, UINT *, UINT *, UINT *, DWORD, DWORD *, DWORD);

static const GUID IID_IDirectInput8A_ = {0xBF798030, 0x483A, 0x4DA2, {0xAA, 0x99, 0x5D, 0x64, 0xED, 0x36, 0x97, 0x00}};

int main(void)
{
    WSADATA wsa;
    char host[256];
    void *input = NULL;
    UINT w = 8, h = 8;
    static void *not_a_device[64];

    WSAStartup(MAKEWORD(2, 2), &wsa);
    gethostname(host, sizeof host);
    struct hostent *e = gethostbyname(host);
    printf("own address %s\n", e ? inet_ntoa(*(struct in_addr *)e->h_addr_list[0]) : "none");
    printf("dinput8 %08lx\n", (unsigned long)DirectInput8Create(GetModuleHandleA(NULL), 0x0800, &IID_IDirectInput8A_, &input, NULL));
    printf("texture check %08lx\n", (unsigned long)D3DXCheckTextureRequirements(not_a_device, &w, &h, NULL, 0, NULL, 0));
    fflush(stdout);
    for (;;) {
        MSG m;
        while (PeekMessageA(&m, NULL, 0, 0, PM_REMOVE))
            DispatchMessageA(&m);
        Sleep(10);
    }
}

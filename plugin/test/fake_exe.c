/* A pretend BattlefrontII.exe: makes the same calls into Windows that the
 * plugin hooks, then runs a message loop like the game's. */
#include <winsock2.h>
#include <windows.h>
#include <stdio.h>

HRESULT WINAPI DirectInput8Create(HINSTANCE, DWORD, const void *, void **, void *);
HRESULT WINAPI D3DXCheckTextureRequirements(void *, UINT *, UINT *, UINT *, DWORD, DWORD *, DWORD);

static const GUID IID_IDirectInput8A_ = {0xBF798030, 0x483A, 0x4DA2, {0xAA, 0x99, 0x5D, 0x64, 0xED, 0x36, 0x97, 0x00}};

static SOCKET listen_on(WORD port)
{
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    u_long on = 1;
    SOCKET s = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    printf("port %u: %d\n", port, bind(s, (struct sockaddr *)&a, sizeof a));
    ioctlsocket(s, FIONBIO, &on);
    return s;
}

/* Echoes what players send, and answers searches with a broadcast. */
static void network(SOCKET game, SOCKET search, SOCKET broadcast)
{
    char buf[2048];
    struct sockaddr_in from;
    int n, len = sizeof from;
    if ((n = recvfrom(game, buf, sizeof buf, 0, (struct sockaddr *)&from, &len)) >= 0)
        sendto(game, buf, n, 0, (struct sockaddr *)&from, sizeof from);
    len = sizeof from;
    if ((n = recvfrom(search, buf, sizeof buf, 0, (struct sockaddr *)&from, &len)) > 0 && buf[0] == 0) {
        buf[0] = 1;
        send(broadcast, buf, n, 0);
    }
}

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
    SOCKET game = listen_on(3658), search = listen_on(3656), broadcast = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    struct sockaddr_in all = {.sin_family = AF_INET, .sin_port = htons(3656), .sin_addr.s_addr = INADDR_BROADCAST};
    BOOL on = TRUE;
    setsockopt(broadcast, SOL_SOCKET, SO_BROADCAST, (char *)&on, sizeof on);
    connect(broadcast, (struct sockaddr *)&all, sizeof all);
    fflush(stdout);
    for (;;) {
        MSG m;
        while (PeekMessageA(&m, NULL, 0, 0, PM_REMOVE))
            DispatchMessageA(&m);
        network(game, search, broadcast);
        Sleep(10);
    }
}

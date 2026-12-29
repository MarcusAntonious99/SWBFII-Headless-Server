/* dinput8.dll for a player's game: lets it find and join a server over
 * Tailscale (NET-9). It isn't needed on the server's own network.
 *
 * The game looks for servers with a broadcast, which Tailscale doesn't carry.
 * So this sends each search straight to the server in swbf2-server.txt too, from
 * the same port, and the server answers it (see net.c). The game also stops
 * itself when a server's address isn't one of a local network, which Tailscale's
 * 100.x addresses aren't. So the game gets to see another address for it.
 *
 * It only changes calls that the game makes to Windows, not the game itself, so
 * it doesn't depend on the game's version. It stays idle without an address. */
#include "../proxy.h"

#include <stdio.h>
#include <string.h>

#define SEARCH_PORT 3656
#define SHOWN "10.99.99.1" /* for a server that has no local address */
#define OWN "10.99.99.2"   /* for a PC that has none */

#ifndef SIO_UDP_CONNRESET
#define SIO_UDP_CONNRESET _WSAIOW(IOC_VENDOR, 12)
#endif

static char config[MAX_PATH];
static DWORD server, shown; /* the server's address, and what the game sees */
static SOCKET searching = INVALID_SOCKET;

static int is_local(DWORD ip)
{
    ip = ntohl(ip);
    return ip >> 24 == 10 || ip >> 20 == 0xAC1 || ip >> 16 == 0xC0A8;
}

/* The first line that isn't empty or a comment. */
static void read_config(void)
{
    char line[200];
    FILE *f = fopen(config, "r");
    if (!f)
        return;
    while (!server && fgets(line, sizeof line, f)) {
        char *word = strtok(line, " \t\r\n");
        if (word && !strncmp(word, "\xEF\xBB\xBF", 3)) /* Notepad's mark */
            word += 3;
        if (!word || !*word || *word == '#')
            continue;
        DWORD ip = inet_addr(word);
        if (ip == INADDR_NONE || ip == 0 || strspn(word, "0123456789.") != strlen(word))
            break;
        server = ip;
    }
    fclose(f);
    shown = is_local(server) ? server : inet_addr(SHOWN);
}

static int WINAPI on_bind(SOCKET s, const struct sockaddr *to, int len)
{
    int r = bind(s, to, len);
    if (r == 0 && ((const struct sockaddr_in *)to)->sin_port == htons(SEARCH_PORT)) {
        /* Without this, a server that is off makes the next receive fail. */
        BOOL off = FALSE;
        DWORD n;
        WSAIoctl(s, SIO_UDP_CONNRESET, &off, sizeof off, NULL, 0, &n, NULL, NULL);
        searching = s;
    }
    return r;
}

static int WINAPI on_closesocket(SOCKET s)
{
    if (s == searching)
        searching = INVALID_SOCKET;
    return closesocket(s);
}

/* The game uses this for its broadcasts only; a search begins with 0. */
static int WINAPI on_send(SOCKET s, const char *buf, int n, int flags)
{
    if (n > 0 && buf[0] == 0 && searching != INVALID_SOCKET) {
        struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(SEARCH_PORT), .sin_addr.s_addr = server};
        sendto(searching, buf, n, 0, (struct sockaddr *)&a, sizeof a);
    }
    return send(s, buf, n, flags);
}

static int WINAPI on_sendto(SOCKET s, const char *buf, int n, int flags, const struct sockaddr *to, int len)
{
    struct sockaddr_in a;
    if (to && len >= (int)sizeof a && ((const struct sockaddr_in *)to)->sin_addr.s_addr == shown) {
        memcpy(&a, to, sizeof a);
        a.sin_addr.s_addr = server;
        return sendto(s, buf, n, flags, (struct sockaddr *)&a, sizeof a);
    }
    return sendto(s, buf, n, flags, to, len);
}

static int WINAPI on_recvfrom(SOCKET s, char *buf, int size, int flags, struct sockaddr *from, int *len)
{
    int n = recvfrom(s, buf, size, flags, from, len);
    if (n >= 0 && from && ((struct sockaddr_in *)from)->sin_addr.s_addr == server)
        ((struct sockaddr_in *)from)->sin_addr.s_addr = shown;
    return n;
}

/* The game also stops itself on a PC without a local address. */
static struct hostent *WINAPI on_gethostbyname(const char *name)
{
    static struct in_addr own;
    static char *addrs[] = {(char *)&own, NULL}, *aliases[] = {NULL};
    static struct hostent fake;
    struct hostent *h = gethostbyname(name);
    static char kept[256];
    char me[256];
    if (gethostname(me, sizeof me) != 0 || (name && *name && _stricmp(name, me) != 0))
        return h;
    for (char **a = h ? h->h_addr_list : addrs + 1; *a; a++)
        if (is_local(((struct in_addr *)*a)->s_addr))
            return h;
    own.s_addr = inet_addr(OWN);
    fake = (struct hostent){.h_name = strcpy(kept, me), .h_aliases = aliases, .h_addrtype = AF_INET, .h_length = 4, .h_addr_list = addrs};
    return &fake;
}

static void hook(void)
{
    hook_import("ws2_32.dll", "bind", on_bind);
    hook_import("ws2_32.dll", "closesocket", on_closesocket);
    hook_import("ws2_32.dll", "send", on_send);
    hook_import("ws2_32.dll", "sendto", on_sendto);
    hook_import("ws2_32.dll", "recvfrom", on_recvfrom);
    hook_import("ws2_32.dll", "gethostbyname", on_gethostbyname);
}

HRESULT WINAPI DirectInput8Create(HINSTANCE inst, DWORD version, const void *iid, void **out, void *outer)
{
    static int before;
    if (!before++) {
        if (server)
            hook(); /* again: a protected game fills in its import table late */
        else
            MessageBoxA(NULL,
                        "Open swbf2-server.txt in the game's folder and enter the server's address there, "
                        "such as 100.101.102.103. Then start the game again.\n\n"
                        "Until then you can play as usual, but you won't see that server.",
                        "Battlefront II add-on for Tailscale", MB_OK | MB_ICONINFORMATION | MB_TOPMOST);
    }
    return real_input(inst, version, iid, out, outer);
}

BOOL WINAPI DllMain(HINSTANCE inst, DWORD reason, void *reserved)
{
    (void)reserved;
    if (reason != DLL_PROCESS_ATTACH)
        return TRUE;
    DisableThreadLibraryCalls(inst);
    char log[MAX_PATH];
    DWORD n = GetModuleFileNameA(inst, config, sizeof config);
    char *file = strrchr(config, '\\');
    if (!n || n > sizeof config - 32 || !file)
        return TRUE;
    strcpy(file + 1, "swbf2-addon.log");
    strcpy(log, config);
    strcpy(file + 1, "swbf2-server.txt");
    open_log(log);
    read_config();
    log_line("server %s", server ? inet_ntoa(*(struct in_addr *)&server) : "not set");
    if (server)
        hook();
    return TRUE;
}

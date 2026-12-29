/* Answers to players who aren't simply on our own network (NET-8, NET-9).
 *
 * The game listens on all addresses and leaves it to the system which one its
 * answers come from. For a player with a Tailscale address that is our own
 * Tailscale address, even if they asked our LAN address, and their game waits
 * forever for an answer from the one it asked. Wine can't choose the address a
 * packet leaves from. So swbfd listens on the LAN address itself and passes the
 * packets on through this machine's loopback, each with the player's address
 * (4 bytes) and port (2) in front. Whoever came that way gets answers that way.
 * Broadcasts and packets to other addresses reach the game as before, and so
 * does everything if there is no relay.
 *
 * The game also answers a search for servers with a broadcast, which doesn't
 * leave the LAN. The players' add-on sends its search straight to us, and gets
 * a copy of the answer. */
#include "plugin.h"

#include <stdio.h>
#include <string.h>

#define SEARCH_PORT 3656
#define GAME_PORT 3658
#define PACKET_MAX 2048 /* the game's receive buffer */
#define SEARCH_MS 10000 /* how long somebody who searches gets answers */

struct channel {
    WORD port;
    SOCKET game;  /* the game's own socket */
    SOCKET relay; /* to swbfd */
};

static struct channel channels[2] = {{SEARCH_PORT, INVALID_SOCKET, INVALID_SOCKET}, {GAME_PORT, INVALID_SOCKET, INVALID_SOCKET}};
#define SEARCH (&channels[0])
#define GAME (&channels[1])

struct peer {
    DWORD ip;
    WORD port;
    BYTE relayed;
    DWORD at;
};

static struct peer players[64];   /* who talks to us through the relay */
static struct peer searchers[32]; /* who looked for servers lately */

static struct peer *find(struct peer *list, int n, const struct sockaddr_in *a)
{
    for (int i = 0; i < n; i++)
        if (list[i].ip == a->sin_addr.s_addr && list[i].port == a->sin_port)
            return &list[i];
    return NULL;
}

/* Their place in the list, or that of whoever was quiet for longest. */
static struct peer *remember(struct peer *list, int n, const struct sockaddr_in *a)
{
    struct peer *p = find(list, n, a);
    DWORD now = GetTickCount();
    if (!p) {
        p = &list[0];
        for (int i = 0; i < n && p->ip; i++)
            if (!list[i].ip || now - list[i].at > now - p->at)
                p = &list[i];
        p->ip = a->sin_addr.s_addr;
        p->port = a->sin_port;
    }
    p->at = now;
    return p;
}

static int relay_receive(SOCKET relay, char *buf, int size, struct sockaddr_in *from)
{
    char packet[6 + PACKET_MAX];
    int n = recv(relay, packet, sizeof packet, 0) - 6;
    if (n < 0 || n > size)
        return -1;
    memset(from, 0, sizeof *from);
    from->sin_family = AF_INET;
    memcpy(&from->sin_addr, packet, 4);
    memcpy(&from->sin_port, packet + 4, 2);
    memcpy(buf, packet + 6, (size_t)n);
    return n;
}

static int relay_send(SOCKET relay, const char *buf, int n, DWORD ip, WORD port)
{
    char packet[6 + PACKET_MAX];
    if (n < 0 || n > PACKET_MAX)
        return SOCKET_ERROR;
    memcpy(packet, &ip, 4);
    memcpy(packet + 4, &port, 2);
    memcpy(packet + 6, buf, (size_t)n);
    return send(relay, packet, n + 6, 0) < 0 ? SOCKET_ERROR : n;
}

static int is_private(DWORD ip) /* in host order */
{
    return ip >> 24 == 10 || ip >> 20 == 0xAC1 || ip >> 16 == 0xC0A8 || ip >> 16 == 0xA9FE;
}

static void note_search(const struct sockaddr_in *from, int relayed)
{
    DWORD ip = ntohl(from->sin_addr.s_addr);
    if (!may_join(ip))
        return;
    /* On the LAN they hear the broadcast too, and the second answer is the same.
     * They can't be told from others by address alone: Tailscale in a container
     * passes everybody on under its own or our loopback address. */
    if ((relayed || !is_private(ip)) && !find(searchers, 32, from))
        log_line("%s searches for servers from another network", inet_ntoa(from->sin_addr));
    remember(searchers, 32, from)->relayed = (BYTE)relayed;
}

static int WINAPI net_bind(SOCKET s, const struct sockaddr *to, int len)
{
    WORD port = ntohs(((const struct sockaddr_in *)to)->sin_port);
    struct channel *c = port == SEARCH_PORT ? SEARCH : port == GAME_PORT ? GAME : NULL;
    if (c && c->relay != INVALID_SOCKET) {
        BOOL on = TRUE; /* swbfd has the same port on the LAN address */
        setsockopt(s, SOL_SOCKET, SO_REUSEADDR, (char *)&on, sizeof on);
    }
    int r = bind(s, to, len);
    if (c && r == 0) {
        char old[PACKET_MAX];
        c->game = s;
        while (c->relay != INVALID_SOCKET && recv(c->relay, old, sizeof old, 0) > 0)
            ; /* left over from the last socket */
    }
    return r;
}

static int WINAPI net_closesocket(SOCKET s)
{
    for (int i = 0; i < 2; i++)
        if (channels[i].game == s)
            channels[i].game = INVALID_SOCKET;
    return closesocket(s);
}

static int WINAPI net_recvfrom(SOCKET s, char *buf, int size, int flags, struct sockaddr *from, int *from_len)
{
    struct channel *c = s == SEARCH->game ? SEARCH : s == GAME->game ? GAME : NULL;
    if (!c || !from || !from_len || *from_len < (int)sizeof(struct sockaddr_in))
        return recvfrom(s, buf, size, flags, from, from_len);

    struct sockaddr_in *a = (struct sockaddr_in *)from;
    int relayed = 1, n = c->relay == INVALID_SOCKET ? -1 : relay_receive(c->relay, buf, size, a);
    if (n >= 0) {
        *from_len = sizeof *a;
    } else {
        relayed = 0;
        n = recvfrom(s, buf, size, flags, from, from_len);
        if (n < 0)
            return n;
    }
    if (c == SEARCH) {
        if (n > 0 && buf[0] == 0)
            note_search(a, relayed);
    } else if (relayed) {
        remember(players, 64, a);
    } else {
        struct peer *p = find(players, 64, a);
        if (p) /* they now ask another of our addresses */
            p->ip = 0;
    }
    return n;
}

static int WINAPI net_sendto(SOCKET s, const char *buf, int n, int flags, const struct sockaddr *to, int len)
{
    const struct sockaddr_in *a = (const struct sockaddr_in *)to;
    if (s == GAME->game && GAME->relay != INVALID_SOCKET && a && find(players, 64, a))
        return relay_send(GAME->relay, buf, n, a->sin_addr.s_addr, a->sin_port);
    return sendto(s, buf, n, flags, to, len);
}

/* The game uses this for its broadcasts only. Each answer repeats a number from
 * the search, so an answer to somebody else's search does no harm. */
static int WINAPI net_send(SOCKET s, const char *buf, int n, int flags)
{
    if (n > 0 && buf[0] == 1 && SEARCH->game != INVALID_SOCKET) {
        for (int i = 0; i < 32; i++) {
            const struct peer *p = &searchers[i];
            if (!p->ip || GetTickCount() - p->at > SEARCH_MS)
                continue;
            struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = p->port, .sin_addr.s_addr = p->ip};
            if (p->relayed)
                relay_send(SEARCH->relay, buf, n, p->ip, p->port);
            else
                sendto(SEARCH->game, buf, n, 0, (struct sockaddr *)&a, sizeof a);
        }
    }
    return send(s, buf, n, flags);
}

/* The password shows swbfd that it's us, and from which port we talk. */
static SOCKET open_relay(unsigned port, const char *password)
{
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons((WORD)port), .sin_addr.s_addr = htonl(INADDR_LOOPBACK)};
    SOCKET s = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    int space = 1 << 18;
    u_long on = 1;
    setsockopt(s, SOL_SOCKET, SO_RCVBUF, (char *)&space, sizeof space);
    if (connect(s, (struct sockaddr *)&a, sizeof a) == 0 && ioctlsocket(s, FIONBIO, &on) == 0 &&
        send(s, password, (int)strlen(password), 0) > 0)
        return s;
    log_line("can't reach the relay (error %d)", WSAGetLastError());
    closesocket(s);
    return INVALID_SOCKET;
}

void net_init(void)
{
    char v[128], password[65];
    unsigned search, game;
    WSADATA wsa;
    WSAStartup(MAKEWORD(2, 2), &wsa);
    if (GetEnvironmentVariableA("SWBF_RELAY", v, sizeof v) && sscanf(v, "%u,%u,%64s", &search, &game, password) == 3) {
        SEARCH->relay = open_relay(search, password);
        GAME->relay = open_relay(game, password);
    }
    hook_import("ws2_32.dll", "bind", net_bind);
    hook_import("ws2_32.dll", "closesocket", net_closesocket);
    hook_import("ws2_32.dll", "recvfrom", net_recvfrom);
    hook_import("ws2_32.dll", "sendto", net_sendto);
    hook_import("ws2_32.dll", "send", net_send);
}

/* The remote console server. The wire format is that of SWBF2Admin's
 * RconServer (https://github.com/jweigelt/swbf2admin), described in
 * internal/rcon/rcon.go. Two things differ on purpose: it listens on
 * 127.0.0.1 only, and commands run on the game's main thread. */
#include "plugin.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wincrypt.h>

#define MAX_CLIENTS 8
#define PUMP_WAIT_MS 2000   /* below the client's timeout */
#define NO_PUMP_MS 15000    /* no main thread seen for this long: run directly */

static CRITICAL_SECTION clients_lock, command_lock, job_lock;
static SOCKET clients[MAX_CLIENTS];
static HANDLE job_done;
static enum { IDLE, WAITING, FINISHED } job_state;
static const char *job_command;
static char *job_out;
static DWORD last_pump;

static void md5_hex(const char *s, char out[33])
{
    HCRYPTPROV prov = 0;
    HCRYPTHASH hash = 0;
    BYTE sum[16] = {0};
    DWORD n = sizeof sum;
    out[0] = 0;
    if (CryptAcquireContextA(&prov, NULL, NULL, PROV_RSA_FULL, CRYPT_VERIFYCONTEXT) &&
        CryptCreateHash(prov, CALG_MD5, 0, 0, &hash) &&
        CryptHashData(hash, (const BYTE *)s, (DWORD)strlen(s), 0) &&
        CryptGetHashParam(hash, HP_HASHVAL, sum, &n, 0))
        for (int i = 0; i < 16; i++)
            sprintf(out + 2 * i, "%02x", sum[i]);
    if (hash)
        CryptDestroyHash(hash);
    if (prov)
        CryptReleaseContext(prov, 0);
}

static int send_all(SOCKET s, const char *p, int n)
{
    while (n > 0) {
        int k = send(s, p, n, 0);
        if (k <= 0)
            return 0;
        p += k;
        n -= k;
    }
    return 1;
}

static int recv_all(SOCKET s, char *p, int n)
{
    while (n > 0) {
        int k = recv(s, p, n, 0);
        if (k <= 0)
            return 0;
        p += k;
        n -= k;
    }
    return 1;
}

/* Sends text as one message, a row per line. The caller holds clients_lock, so
 * messages from different threads don't mix. */
static int send_text(SOCKET s, const char *text)
{
    static char buf[1 + 255 * 256];
    int len = 1, rows = 0;
    while (*text && rows < 255) {
        size_t n = strcspn(text, "\n");
        size_t k = n > 254 ? 254 : n;
        buf[len++] = (char)(k + 1);
        memcpy(buf + len, text, k);
        len += (int)k;
        buf[len++] = 0;
        rows++;
        text += n + (text[n] == '\n');
    }
    buf[0] = (char)rows;
    return send_all(s, buf, len);
}

void rcon_broadcast(const char *row)
{
    EnterCriticalSection(&clients_lock);
    for (int i = 0; i < MAX_CLIENTS; i++)
        if (clients[i] != INVALID_SOCKET)
            send_text(clients[i], row);
    LeaveCriticalSection(&clients_lock);
}

static int main_thread_only(const char *command)
{
    return strncmp(command, "/lua ", 5) == 0 || strncmp(command, "/livemap", 8) == 0 || strncmp(command, "/award ", 7) == 0 ||
           strncmp(command, "/unaward ", 9) == 0 || strncmp(command, "/kill ", 6) == 0 || strncmp(command, "/hero ", 6) == 0;
}

static void execute(const char *command, char *out)
{
    if (strncmp(command, "/minplayers ", 12) == 0) { /* ours, not the game's */
        set_min_players(atoi(command + 12));
        strcpy(out, "ok");
    } else if (!game_ready()) {
        strcpy(out, "busy");
    } else if (strncmp(command, "/lua ", 5) == 0) {
        if (game_lua(command + 5, strlen(command + 5), out, RESPONSE_MAX) == 0 && !*out)
            strcpy(out, "ok");
    } else if (strncmp(command, "/award ", 7) == 0) { /* ours */
        char what[8] = "";
        sscanf(command + 7, "%*d %7s", what);
        game_award(atoi(command + 7), what, strstr(command, " map") != NULL, out);
    } else if (strncmp(command, "/unaward ", 9) == 0) { /* ours */
        char what[8] = "";
        sscanf(command + 9, "%*d %7s", what);
        game_unaward(atoi(command + 9), what, out);
    } else if (strncmp(command, "/kill ", 6) == 0) { /* ours */
        game_kill(atoi(command + 6), out);
    } else if (strncmp(command, "/hero ", 6) == 0) { /* ours */
        if (strstr(command, " other"))
            game_other_hero(atoi(command + 6), out);
        else
            game_hero(atoi(command + 6), out);
    } else if (strcmp(command, "/totals") == 0) { /* ours */
        game_totals(out, RESPONSE_MAX);
    } else if (strncmp(command, "/livemap", 8) == 0) { /* ours too */
        game_live_map(strcmp(command + 8, " units") == 0, out, RESPONSE_MAX);
    } else {
        game_command(command, out, RESPONSE_MAX);
    }
}

void rcon_pump(void)
{
    static int inside; /* a command may itself run the message loop */
    last_pump = GetTickCount();
    if (inside)
        return;
    inside = 1;
    game_award_step();
    game_hero_step();
    game_sides_step();
    if (job_state == WAITING) {
        EnterCriticalSection(&job_lock);
        if (job_state == WAITING) {
            execute(job_command, job_out);
            job_state = FINISHED;
            SetEvent(job_done);
        }
        LeaveCriticalSection(&job_lock);
    }
    inside = 0;
}

/* Runs a command on the main thread and waits for its output. */
static void run(const char *command, char *out)
{
    EnterCriticalSection(&command_lock);
    out[0] = 0;
    if (strncmp(command, "/sides ", 7) == 0) { /* ours; comes between maps, when the main thread is busy */
        game_sides(command + 7);
        strcpy(out, "ok");
        LeaveCriticalSection(&command_lock);
        return;
    }
    if (GetTickCount() - last_pump > NO_PUMP_MS) {
        if (main_thread_only(command))
            strcpy(out, "busy");
        else
            execute(command, out);
        LeaveCriticalSection(&command_lock);
        return;
    }
    EnterCriticalSection(&job_lock);
    ResetEvent(job_done);
    job_command = command;
    job_out = out;
    job_state = WAITING;
    LeaveCriticalSection(&job_lock);

    WaitForSingleObject(job_done, PUMP_WAIT_MS);
    EnterCriticalSection(&job_lock); /* also waits for a command under way */
    if (job_state == WAITING)
        strcpy(out, "busy");
    job_state = IDLE;
    LeaveCriticalSection(&job_lock);
    LeaveCriticalSection(&command_lock);
}

static DWORD WINAPI serve(void *arg)
{
    SOCKET s = (SOCKET)(UINT_PTR)arg;
    char login[33], want[33], ok, *out = malloc(RESPONSE_MAX);
    int slot = -1;

    md5_hex(game_admin_password(), want);
    ok = out && recv_all(s, login, 33) && login[32] == 0x64 && want[0] && *game_admin_password() && memcmp(login, want, 32) == 0;
    EnterCriticalSection(&clients_lock);
    for (int i = 0; ok && i < MAX_CLIENTS && slot < 0; i++)
        if (clients[i] == INVALID_SOCKET)
            slot = i;
    ok = slot >= 0;
    send_all(s, &ok, 1);
    if (ok)
        clients[slot] = s;
    LeaveCriticalSection(&clients_lock);

    while (ok) {
        unsigned char head[2];
        char command[256];
        if (!recv_all(s, (char *)head, 2) || head[1] == 0 || !recv_all(s, command, head[1]))
            break;
        command[head[1]] = 0; /* head[1] is at most 255 */
        run(command, out);
        EnterCriticalSection(&clients_lock);
        ok = send_text(s, out);
        LeaveCriticalSection(&clients_lock);
    }

    if (slot >= 0) {
        EnterCriticalSection(&clients_lock);
        clients[slot] = INVALID_SOCKET;
        LeaveCriticalSection(&clients_lock);
    }
    closesocket(s);
    free(out);
    return 0;
}

static DWORD WINAPI listen_thread(void *arg)
{
    WSADATA wsa;
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons((u_short)(UINT_PTR)arg)};
    a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    WSAStartup(MAKEWORD(2, 2), &wsa);
    SOCKET l = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if (l == INVALID_SOCKET || bind(l, (struct sockaddr *)&a, sizeof a) != 0 || listen(l, MAX_CLIENTS) != 0) {
        log_line("remote console: can't listen on 127.0.0.1:%u (error %d)", ntohs(a.sin_port), WSAGetLastError());
        return 1;
    }
    log_line("remote console on 127.0.0.1:%u", ntohs(a.sin_port));
    for (;;) {
        SOCKET s = accept(l, NULL, NULL);
        if (s == INVALID_SOCKET) {
            Sleep(100);
            continue;
        }
        /* A stuck client must not hold up the game's main thread. */
        DWORD timeout = 1000;
        setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, (char *)&timeout, sizeof timeout);
        HANDLE t = CreateThread(NULL, 0, serve, (void *)(UINT_PTR)s, 0, NULL);
        if (t)
            CloseHandle(t);
        else
            closesocket(s);
    }
}

void rcon_start(unsigned short port)
{
    InitializeCriticalSection(&clients_lock);
    InitializeCriticalSection(&command_lock);
    InitializeCriticalSection(&job_lock);
    for (int i = 0; i < MAX_CLIENTS; i++)
        clients[i] = INVALID_SOCKET;
    job_done = CreateEventA(NULL, TRUE, FALSE, NULL);
    last_pump = GetTickCount();
    CloseHandle(CreateThread(NULL, 0, listen_thread, (void *)(UINT_PTR)port, 0, NULL));
}

/* Replaces game.c in the test build: a tiny game with a two-map list. The chat
 * function has the unusual calling convention of the real one. */
#include "plugin.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static char password[64], response[RESPONSE_MAX], maps[8][32], name[64] = "?";
static int count;
static DWORD busy_until, main_thread;

static void add_map(const char *m)
{
    if (count < 8)
        snprintf(maps[count++], 32, "%s", m);
}

int game_init(void)
{
    main_thread = GetCurrentThreadId();
    for (int i = 1; i < __argc; i++) {
        if (!strcmp(__argv[i], "/adminpw"))
            snprintf(password, sizeof password, "%s", __argv[i + 1]);
        if (!strcmp(__argv[i], "/gamename"))
            snprintf(name, sizeof name, "%s", __argv[i + 1]);
    }
    add_map(__argv[__argc - 1]);
    return 1;
}

void game_min_players(int n) { log_line("minimum players %d", n); }
int game_ended(void) { return GetTickCount() < busy_until; }
int game_steps(void) { return !game_ended(); }
int game_ready(void) { return !game_ended(); }
int may_join(DWORD ip) { return ip != 0; }
const char *game_admin_password(void) { return password; }

__attribute__((used)) static void __cdecl chat_input_c(int output, const wchar_t *text, int sender, int type)
{
    char c[256], *arg;
    snprintf(c, sizeof c, "%ls", text);
    if (output != -1 || sender != 0 || type != 0 || GetCurrentThreadId() != main_thread) {
        strcpy(response, "bad call\n");
        return;
    }
    arg = strchr(c, ' ');
    if (arg)
        *arg++ = 0;
    response[0] = 0;
    if (!strcmp(c, "/status")) {
        sprintf(response, "Server name : %s\nServer IP   : 0.0.0.0\nVersion     : 1.1\nMax players : 32\nPassword    : \n"
                          "Current map : %s\nNext map    : %s\nGame mode   : CON\nPlayers     : 1/0/0\nScores      : 0/0/0\n"
                          "Tickets     : 100/90\nFF enabled  : yes\nHeroes      : no\n",
                name, maps[0], maps[count > 1]);
    } else if (!strcmp(c, "/players")) {
        strcpy(response, "1  \"KJC_Obi-Wan\"     Rep 0   0   0   83  d9728d39-737d-47cd7c51bef0c7417274098ee3f90807fe\n");
    } else if (!strcmp(c, "/maps")) {
        for (int i = 0; i < count; i++)
            strcat(strcat(response, i ? ", " : ""), maps[i]);
        strcat(response, "\n");
    } else if (!strcmp(c, "/addmap") && arg) {
        add_map(arg);
        strcpy(response, "map added\n");
    } else if (!strcmp(c, "/dropmap") && arg) {
        for (int i = 0; i < count; i++)
            if (!strcmp(maps[i], arg)) {
                memmove(maps[i], maps[i + 1], (size_t)(7 - i) * 32);
                count--;
                break;
            }
    } else if (!strcmp(c, "/endgame")) {
        char first[32];
        strcpy(first, maps[0]);
        memmove(maps[0], maps[1], (size_t)(count - 1) * 32);
        strcpy(maps[count - 1], first);
        busy_until = GetTickCount() + 700;
    } else if (!strcmp(c, "/say") && arg) {
        char line[300];
        snprintf(line, sizeof line, "\tadmin\t%s", arg);
        rcon_broadcast(line);
    } else if (!strcmp(c, "/shutdown")) {
        ExitProcess(0);
    } else {
        strcpy(response, "command not found\n");
    }
}

/* ecx and edx hold the first two arguments, the stack the other two; the
 * caller cleans up. */
__attribute__((naked)) static void chat_input(void)
{
    __asm__("movl 4(%esp), %eax\n\t" /* sender */
            "pushl 8(%esp)\n\t"      /* type */
            "pushl %eax\n\t"
            "pushl %edx\n\t"
            "pushl %ecx\n\t"
            "call _chat_input_c\n\t"
            "addl $16, %esp\n\t"
            "ret");
}

void game_command(const char *command, char *out, size_t size)
{
    wchar_t wide[256];
    MultiByteToWideChar(CP_ACP, 0, command, -1, wide, 256);
    call_chat_input((void *)chat_input, -1, wide, 0, 0);
    snprintf(out, size, "%s", response);
}

int game_lua(const char *code, size_t len, char *out, size_t size)
{
    (void)code, (void)len, (void)size;
    *out = 0;
    return 0;
}

void game_totals(char *out, size_t size) { snprintf(out, size, "1 7 5 2\n"); }

void game_award(int slot, const char *what, int until_map_ends, char *out)
{
    strcpy(out, slot != 1 ? "gone" : !*what ? "none" : until_map_ends ? "later" : "given");
}
void game_unaward(int slot, const char *what, char *out) { strcpy(out, slot != 1 ? "gone" : strcmp(what, "all") ? "none" : "taken"); }
void game_kill(int slot, char *out) { strcpy(out, slot != 1 ? "gone" : "killed"); }

void game_award_step(void) {}

void game_sides_step(void) {}
void game_sides(const char *slots) { log_line("sides %s", slots); }

void game_hero(int slot, char *out) { strcpy(out, slot != 1 ? "gone" : "taken"); }

void game_other_hero(int slot, char *out) { strcpy(out, slot != 1 ? "gone" : "later"); }
void game_hero_step(void) {}

void game_live_map(int units, char *out, size_t size)
{
    snprintf(out, size, "t 1 Republic\nc cp1 1 -40 25%s", units ? "\nh 1 7 3 -4 v" : "");
}

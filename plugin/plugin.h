#ifndef SWBF_PLUGIN_H
#define SWBF_PLUGIN_H

#include <winsock2.h>
#include <windows.h>

#define RESPONSE_MAX 65536

void log_line(const char *fmt, ...) __attribute__((format(printf, 1, 2)));

/* rcon.c: the remote console server */
void rcon_start(unsigned short port);
void rcon_pump(void);                 /* call often on the game's main thread */
void rcon_broadcast(const char *row); /* one unprompted row to every client */

/* main.c */
void set_min_players(int n);

/* game.c, or test/fake_game.c in the test build: everything that depends on
 * the exact build of BattlefrontII.exe */
int game_init(void);  /* 0 if this build of the game is not supported */
int game_ready(void); /* 0 while a map is loading or ending */
int game_ended(void); /* 1 from a match end until the next map is loaded */
int game_over(void);  /* 1 from a match end until the next map starts loading */
void game_min_players(int n); /* players needed before a map begins */
const char *game_admin_password(void);
/* Runs "/command" and copies its output. Main thread only. */
void game_command(const char *command, char *out, size_t size);
/* Runs Lua code; returns 0 on success. Main thread only. */
int game_lua(const char *code, size_t len);

/* Calls the game's chat input function, which takes two arguments in ecx and
 * edx and two on the stack, and leaves the stack to its caller. */
static inline void call_chat_input(void *fn, int output, const wchar_t *text, int sender, int type)
{
    __asm__ volatile(
        "pushl %[type]\n\t"
        "pushl %[sender]\n\t"
        "call *%[fn]\n\t"
        "addl $8, %%esp"
        : "+c"(output), "+d"(text)
        : [type] "S"(type), [sender] "D"(sender), [fn] "a"(fn)
        : "memory", "cc");
}

#endif

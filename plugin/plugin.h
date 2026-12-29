#ifndef SWBF_PLUGIN_H
#define SWBF_PLUGIN_H

#include "proxy.h"

#define RESPONSE_MAX 65536

/* rcon.c: the remote console server */
void rcon_start(unsigned short port);
void rcon_pump(void);                 /* call often on the game's main thread */
void rcon_broadcast(const char *row); /* one unprompted row to every client */

/* net.c: answers to players on other networks */
void net_init(void);

/* main.c */
void set_min_players(int n);

/* game.c, or test/fake_game.c in the test build: everything that depends on
 * the exact build of BattlefrontII.exe */
int game_init(void);  /* 0 if this build of the game is not supported */
int game_ready(void); /* 0 while a map is loading or ending */
int game_ended(void); /* 1 from a match end until the next map is loaded */
int game_steps(void); /* 0 until a map begins, and above 0 while it is played */
void game_min_players(int n); /* players needed before a map begins */
int may_join(DWORD ip);       /* whether the settings let this address join */
const char *game_admin_password(void);
/* Runs "/command" and copies its output. Main thread only. */
void game_command(const char *command, char *out, size_t size);
/* Runs Lua code and copies its first result, or the error. Returns 0 on
 * success. Main thread only. */
int game_lua(const char *code, size_t len, char *out, size_t size);
/* "slot score kills deaths" of every player, a row each. Main thread only. */
void game_totals(char *out, size_t size);
/* Gives a player an award by its number ("0" to "8"), the one for the "weapon"
 * of their class, or "all" that work for it, for one life or until the map ends.
 * Says given, later, none, dead or gone. Main thread only. */
void game_award(int slot, const char *what, int until_map_ends, char *out);
/* Takes one or "all" away. Says taken, later, none or gone. */
void game_unaward(int slot, const char *what, char *out);
/* Kills a player. Says killed, dead or gone. Main thread only. */
void game_kill(int slot, char *out);
/* Gives awards again after a respawn. Call often, main thread only. */
void game_award_step(void);
/* Which players start the next map on which side: "SLOTS SLOTS", comma lists for
 * side 1 and side 2, "-" for none. It replaces the earlier call and holds until
 * the player leaves. All others go where the game puts them. Any thread. */
void game_sides(const char *slots);
void game_sides_step(void); /* forgets those who left; call often */
/* Offers a player the hero of their side. Says offered, accepted, gone, off,
 * none or taken. Main thread only. */
void game_hero(int slot, char *out);
/* Makes a player the other side's hero for one life. Says now, later (when they
 * next spawn), gone, off, none or hero. */
void game_other_hero(int slot, char *out);
void game_hero_step(void); /* tidies up after an offer; call often */
/* Command posts, and units if wanted, a row each. Main thread only. */
void game_live_map(int units, char *out, size_t size);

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

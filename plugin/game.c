/* Everything that depends on the exact build of BattlefrontII.exe.
 *
 * All of it has run on the real game, but whether the vote patches stop what
 * they should has not been tried. The addresses and patches come from
 * SWBF2Admin's RconServer by Jan "LeKeks" Weigelt, Yoni and AsLan (GPL-3.0,
 * https://github.com/jweigelt/swbf2admin). They are for the GOG build with the
 * checksum below, whose admin-password and password addresses afrowebster
 * found independently. On any other build nothing here is used. */
#include "plugin.h"

#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wincrypt.h>

static const char SUPPORTED[] = "9737c82a16369918a67ec33f5e07205e7ff89fd05f556cc79cc11027416e5541";

/* Addresses as shown by a disassembler, for the preferred base 0x400000. */
#define VA(x) ((void *)((BYTE *)GetModuleHandleA(NULL) + ((x) - 0x400000)))
#define CHAT_INPUT 0x005B0030          /* runs chat lines and /commands */
#define CHAT_SNPRINTF_SLOT 0x005B2F69  /* operand of the call that formats chat */
#define RESPONSE_BUFFER 0x01FA39D0
#define COMMAND_DETAILS 0x01E58EBC
#define LOGGED_IN 0x01F9C2E2
#define ADMIN_PASSWORD 0x01E64330
#define MAP_STATUS 0x01EB1054
#define IDLE_FLAG 0x01E58EBD
#define TEAMS 0x007EAAA0 /* points to an array of team objects, from index 0 */
#define MIN_PLAYERS 0x007E9E90      /* set by /playercount */
#define MIN_PLAYERS_USED 0x01E663B0 /* the copy the game goes by */
#define STEPS 0x01FA9C4C
#define LUA_STATE 0x01E58E50
#define LUA_LOADBUFFER 0x0069C0C0
#define LUA_PCALL 0x0069CF40
#define LUA_GETTOP 0x0069CC30
#define LUA_SETTOP 0x0069D490
#define LUA_TOSTRING 0x0069D640
#define CHARACTERS 0x01E317D0 /* their number, then pointers to two arrays: */
#define CHARACTER_SIZE 0x1B0
#define COUNTERS_SIZE 0x1F8
#define CONNECTED 0x01ECD570 /* one record of 0x60 bytes per client slot */
#define DROIDEKA_VTABLE 0x0079C04C
#define SET_HEALTH 0x00488820 /* thiscall(health, xmm1 = new value, notify, who did it) */
#define SOLDIER_VTABLE 0x0079DECC /* of the part a character points to */
#define AWARDS_NEEDED 0x0078B490  /* 12 bytes per award */
#define NEW_BOT_AIM 0x00485190 /* thiscall constructor */
#define VOTE_CRASH 0x005D2282
#define VOTE_KICK 0x00599B11
#define PASSWORD_CHECK 0x00599BC5
#define PASSWORD_PLAIN 0x01E31C40

static void patch(DWORD va, const void *bytes, size_t n)
{
    DWORD old;
    void *at = VA(va);
    if (!VirtualProtect(at, n, PAGE_EXECUTE_READWRITE, &old)) {
        log_line("can't patch %08lx", va);
        return;
    }
    memcpy(at, bytes, n);
    VirtualProtect(at, n, old, &old);
    FlushInstructionCache(GetCurrentProcess(), at, n);
}

static int supported_build(void)
{
    char path[MAX_PATH], hex[65] = "";
    BYTE buf[65536], sum[32];
    DWORD n, len = sizeof sum;
    HCRYPTPROV prov = 0;
    HCRYPTHASH hash = 0;
    GetModuleFileNameA(NULL, path, sizeof path);
    HANDLE f = CreateFileA(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    if (f != INVALID_HANDLE_VALUE && CryptAcquireContextA(&prov, NULL, NULL, PROV_RSA_AES, CRYPT_VERIFYCONTEXT) &&
        CryptCreateHash(prov, CALG_SHA_256, 0, 0, &hash)) {
        while (ReadFile(f, buf, sizeof buf, &n, NULL) && n > 0)
            CryptHashData(hash, buf, n, 0);
        if (CryptGetHashParam(hash, HP_HASHVAL, sum, &len, 0))
            for (int i = 0; i < 32; i++)
                sprintf(hex + 2 * i, "%02x", sum[i]);
    }
    if (hash)
        CryptDestroyHash(hash);
    if (prov)
        CryptReleaseContext(prov, 0);
    if (f != INVALID_HANDLE_VALUE)
        CloseHandle(f);
    log_line("game build %s", hex);
    return strcmp(hex, SUPPORTED) == 0;
}

/* Stands in for the snprintf that formats a chat line as "\tname\ttext". */
static int __cdecl chat_snprintf(char *buf, size_t size, const char *fmt, ...)
{
    va_list ap;
    va_start(ap, fmt);
    int n = _vsnprintf(buf, size, fmt, ap);
    va_end(ap);
    if (size)
        buf[size - 1] = 0;
    if (size && buf[0] == '\t')
        rcon_broadcast(buf);
    return n;
}

static void *chat_slot = (void *)chat_snprintf;

/* The game never sets the first values of a bot's wobbling aim, so a new bot
 * gets whatever was in memory. If that isn't a number it spreads to the bot's
 * position and crashes the game, on space maps after a minute or two. Clear the
 * values, then go on with the constructor after its first six bytes. */
void *new_bot_aim_rest __asm__("new_bot_aim_rest");
__attribute__((naked)) static void new_bot_aim(void)
{
    __asm__("movl $0, 0x1C(%ecx)\n\t"
            "movl $0, 0x20(%ecx)\n\t"
            "movl $0, 0x24(%ecx)\n\t"
            "movl $0, 0x28(%ecx)\n\t"
            "pushl %ebp\n\t" /* the six bytes */
            "movl %esp, %ebp\n\t"
            "subl $0x0C, %esp\n\t"
            "jmp *new_bot_aim_rest");
}

static void branch_to(BYTE opcode, DWORD va, void *target)
{
    BYTE code[5] = {opcode};
    DWORD distance = (DWORD)target - ((DWORD)VA(va) + 5);
    memcpy(code + 1, &distance, 4);
    patch(va, code, sizeof code);
}

static void jump_to(DWORD va, void *target) { branch_to(0xE9, va, target); }
static void call_to(DWORD va, void *target) { branch_to(0xE8, va, target); }

/* In LAN mode the game stops itself when a player from any but a private
 * address gets a slot. Leave out that check, and drop the requests of those who
 * may not join before they get so far, in a function that both kinds of
 * request pass and that does nothing by itself. */
#define JOIN_CHECK 0x005D885B   /* jz to an int3 */
#define JOIN_REQUEST 0x005DD580 /* cdecl(source, packet), 1 drops the packet */
#define SOURCE_RECORD 0x005B3CF0 /* fastcall(source), has the address at 0xC */
#define LAN_MODE 0x01FA39C5     /* BYTE */

static enum { FROM_TAILSCALE, FROM_LAN, FROM_ANYONE } join_from;

static int may_join(DWORD ip)
{
    BYTE a = (BYTE)(ip >> 24), b = (BYTE)(ip >> 16);
    if (join_from == FROM_ANYONE || a == 10 || a == 127 || (a == 172 && b >= 16 && b < 32) || (a == 192 && b == 168) ||
        (a == 169 && b == 254))
        return 1;
    return join_from == FROM_TAILSCALE && a == 100 && b >= 64 && b < 128;
}

static int __cdecl join_request(void *source, void *packet)
{
    (void)packet;
    if (!*(const volatile BYTE *)VA(LAN_MODE))
        return 0;
    const BYTE *record = ((const BYTE *(__attribute__((fastcall)) *)(void *))VA(SOURCE_RECORD))(source);
    if (!record)
        return 1;
    const BYTE *at = record + 0xC;
    DWORD ip = (DWORD)at[0] << 24 | (DWORD)at[1] << 16 | (DWORD)at[2] << 8 | at[3];
    if (may_join(ip))
        return 0;
    static DWORD last; /* they try again every few seconds */
    if (ip != last)
        log_line("ignored a join request from %u.%u.%u.%u", at[0], at[1], at[2], at[3]);
    last = ip;
    return 1;
}

/* Balancing the teams. At every map the game puts a player on a side when they
 * have finished loading: side 1 if it has fewer players, else side 2. A side
 * planned for them goes first. It isn't used up, because a player who is still
 * loading the last map gets a side for that one first. */
#define ASSIGN_SIDE_1 0x005B8FF6 /* the two calls of SET_SIDE that do this */
#define ASSIGN_SIDE_2 0x005B9006
#define SET_SIDE 0x005C5440 /* cdecl(slot from 0, side) */

static volatile BYTE planned[64]; /* by slot from 0: 1, 2 or 0 for none */

void game_sides(const char *slots)
{
    BYTE plan[64] = {0};
    for (int side = 1; side <= 2; side++) {
        for (; *slots && *slots != ' '; slots++) {
            int slot = atoi(slots);
            if (slot >= 1 && slot <= 64)
                plan[slot - 1] = (BYTE)side;
            slots += strcspn(slots, ", ");
            if (*slots != ',')
                break;
        }
        slots += strcspn(slots, " ");
        slots += *slots == ' ';
    }
    for (int i = 0; i < 64; i++)
        planned[i] = plan[i];
}

/* Whoever takes the slot of a player who left has no part in the plan. */
void game_sides_step(void)
{
    for (int i = 0; i < 64; i++)
        if (planned[i] && !((const volatile BYTE *)VA(CONNECTED))[i * 0x60])
            planned[i] = 0;
}

static void __cdecl assign_side(int slot, int side)
{
    int plan = slot >= 0 && slot < 64 ? planned[slot] : 0;
    ((void(__cdecl *)(int, int))VA(SET_SIDE))(slot, plan ? plan : side);
}

static void sides_init(void)
{
    call_to(ASSIGN_SIDE_1, (void *)assign_side);
    call_to(ASSIGN_SIDE_2, (void *)assign_side);
}

static void join_init(void)
{
    static const BYTE nops[] = {0x90, 0x90};
    char from[16] = "";
    GetEnvironmentVariableA("SWBF_JOIN_FROM", from, sizeof from);
    join_from = strcmp(from, "lan") == 0 ? FROM_LAN : strcmp(from, "anyone") == 0 ? FROM_ANYONE : FROM_TAILSCALE;
    patch(JOIN_CHECK, nops, sizeof nops);
    jump_to(JOIN_REQUEST, (void *)join_request);
}

static void other_hero_init(void);

int game_init(void)
{
    if (!supported_build())
        return 0;

    void *slot = &chat_slot;
    patch(CHAT_SNPRINTF_SLOT, &slot, sizeof slot);

    /* Two holes through which any client can crash the server or kick others. */
    static const BYTE xor_cl[] = {0x32, 0xC9, 0x90};
    /* Instead of reading the "iVote" setting: and dword [ebp-0x24], 0; nop.
     * SWBF2Admin drops the read, which leaves the setting to chance. */
    static const BYTE no_vote[] = {0x83, 0x65, 0xDC, 0x00, 0x90};
    patch(VOTE_CRASH, xor_cl, sizeof xor_cl);
    patch(VOTE_KICK, no_vote, sizeof no_vote);

    new_bot_aim_rest = VA(NEW_BOT_AIM + 6);
    jump_to(NEW_BOT_AIM, (void *)new_bot_aim);
    other_hero_init();
    join_init();
    sides_init();

    /* The re-release checks join passwords against a Galaxy lobby value.
     * Check against the /password switch instead. */
    if (strstr(GetCommandLineA(), "/password")) {
        BYTE code[29];
        void *plain = VA(PASSWORD_PLAIN);
        memset(code, 0x90, sizeof code);
        /* push 1; push 0x80 stay as they are: the stack is cleared later for
         * both. SWBF2Admin drops them, which spoils the caller's registers. */
        static const BYTE pushes[] = {0x6A, 0x01, 0x68, 0x80, 0x00, 0x00, 0x00};
        memcpy(code, pushes, sizeof pushes);
        code[12] = 0x8D; /* lea eax, [plain] */
        code[13] = 0x05;
        memcpy(code + 14, &plain, 4);
        patch(PASSWORD_CHECK, code, sizeof code);
    }
    return 1;
}

int game_ended(void) { return *(volatile BYTE *)VA(MAP_STATUS) != 0; }

/* The idle flag alone is set too early: near the end of loading the two teams
 * don't exist yet, and /status crashes on the missing scores. */
static int teams_exist(void)
{
    void *volatile *teams = *(void *volatile *volatile *)VA(TEAMS);
    return teams && teams[1] && teams[2];
}

int game_ready(void) { return *(volatile BYTE *)VA(IDLE_FLAG) == 1 && !game_ended() && teams_exist(); }
int game_steps(void) { return *(volatile int *)VA(STEPS); }

void game_min_players(int n)
{
    *(volatile int *)VA(MIN_PLAYERS) = n;
    *(volatile int *)VA(MIN_PLAYERS_USED) = n;
}

const char *game_admin_password(void) { return VA(ADMIN_PASSWORD); }

void game_command(const char *command, char *out, size_t size)
{
    wchar_t wide[256];
    if (!MultiByteToWideChar(CP_ACP, 0, command, -1, wide, 256)) {
        *out = 0;
        return;
    }
    char *response = VA(RESPONSE_BUFFER);
    *response = 0;
    *(BYTE *)VA(LOGGED_IN) = 1;
    *(BYTE *)VA(COMMAND_DETAILS) = 1;
    call_chat_input(VA(CHAT_INPUT), -1 /* output to the buffer */, wide, 0 /* remote */, 0 /* a command */);
    *(BYTE *)VA(LOGGED_IN) = 0;
    *(BYTE *)VA(COMMAND_DETAILS) = 0;
    size_t n = strnlen(response, size - 1);
    memcpy(out, response, n);
    out[n] = 0;
}

int game_lua(const char *code, size_t len, char *out, size_t size)
{
    void *L = *(void **)VA(LUA_STATE);
    int(__cdecl * load)(void *, const char *, size_t, const char *) = VA(LUA_LOADBUFFER);
    int(__cdecl * call)(void *, int, int, int) = VA(LUA_PCALL);
    int(__cdecl * gettop)(void *) = VA(LUA_GETTOP);
    void(__cdecl * settop)(void *, int) = VA(LUA_SETTOP);
    const char *(__cdecl * tostring)(void *, int) = VA(LUA_TOSTRING);
    *out = 0;
    if (!L)
        return -1;
    int top = gettop(L);
    int err = load(L, code, len, "remote console");
    if (!err)
        err = call(L, 0, 1, 0);
    const char *text = tostring(L, -1); /* the result or the error */
    if (text)
        snprintf(out, size, "%s", text);
    settop(L, top);
    return err;
}

/* Rows for the live map, x and z being the game's horizontal axes:
 *   t TEAM NAME        a side's name
 *   c POST TEAM X Z    a command post
 *   h|b TEAM ID X Z [v]  a human or a bot that is alive, v when in a vehicle
 * Each map has a Lua state of its own, so the function is defined per map. The
 * mission's objectives list its posts, once it has set them up; cp1 to cp20 are
 * tried as well, for modes without such a list. Pass GetWorldPosition nothing but
 * posts and units: a region crashes the game, and pcall doesn't catch that. */
static const char LIVE_MAP[] =
    "function SwbfMap(units)\n"
    " local o,posts={},SwbfPosts\n"
    " if not SwbfPosts then local p,found={},false\n"
    "  for k,v in pairs(_G) do local c=type(v)==\"table\" and rawget(v,\"commandPosts\")\n"
    "   if type(c)==\"table\" then for n in pairs(c) do if type(n)==\"string\" then p[string.lower(n)]=1 found=true end end end end\n"
    "  for i=1,20 do p[\"cp\"..i]=1 end\n"
    "  if found then SwbfPosts=p end posts=p end\n"
    " local sides={\"Rebels\",\"Empire\",\"Republic\",\"CIS\",\"Locals\",\"Heroes\",\"Villains\"}\n"
    " for t=1,8 do local n=sides[GetTeamFactionId(t)] if n then table.insert(o,\"t \"..t..\" \"..n) end end\n"
    " for n in pairs(posts) do local t=GetCommandPostTeam(n)\n"
    "  if t then local x,y,z=GetWorldPosition(n)\n"
    "   if x then table.insert(o,string.format(\"c %s %d %.0f %.0f\",n,t,x,z)) end end end\n"
    " if units then for t=1,8 do for i=0,GetTeamSize(t)-1 do local c=GetTeamMember(t,i) local u=c and GetCharacterUnit(c)\n"
    "  if u then local x,y,z=GetWorldPosition(u)\n"
    "   if x then table.insert(o,string.format(\"%s %d %d %.0f %.0f%s\",IsCharacterHuman(c) and \"h\" or \"b\",t,c,x,z,GetCharacterVehicle(c) and \" v\" or \"\")) end end end end end\n"
    " return table.concat(o,\"\\n\")\n"
    "end\n";

static BYTE *character(int i)
{
    BYTE *all = *(BYTE *volatile *)VA(CHARACTERS + 4);
    if (!all || i < 0 || i >= 64 || i >= *(volatile int *)VA(CHARACTERS) || !((const BYTE *)VA(CONNECTED))[i * 0x60])
        return NULL;
    all += i * CHARACTER_SIZE;
    return *(const int *)(all + 0x130) == i ? all : NULL; /* a bot, or nobody */
}

/* The game counts what a player does as a hero apart from the rest, and
 * /players shows only one of the two. Its own scoreboard adds them up. */
void game_totals(char *out, size_t size)
{
    int count = *(volatile int *)VA(CHARACTERS);
    const BYTE *counters = *(const BYTE *volatile *)VA(CHARACTERS + 8);
    size_t used = 0;
    *out = 0;
    if (!counters)
        return;
    for (int i = 0; i < count && i < 64 && used + 64 < size; i++) {
        const BYTE *c = counters + i * COUNTERS_SIZE;
        int score = 0, kills = 0, deaths = 0;
        if (!character(i))
            continue;
        for (int hero = 0; hero < 2; hero++) {
            score += *(const short *)(c + 0x1F0 + 2 * hero);
            kills += *(const WORD *)(c + 4 + 2 * hero) + *(const WORD *)(c + 8 + 2 * hero) - 2 * (c[0xC + hero] + c[0xE + hero]);
            deaths += c[0x5A + hero] + c[0x5C + hero];
        }
        used += (size_t)sprintf(out + used, "%d %d %d %d\n", i + 1, score, kills, deaths);
    }
}

#define FIELD(type, at, offset) (*(type *)((BYTE *)(at) + (offset)))

static BYTE *living_soldier(BYTE *c)
{
    BYTE *part = FIELD(BYTE *, c, 0x148), *s = part - 0x240;
    if (!part || FIELD(void *, part, 0) != VA(SOLDIER_VTABLE))
        return NULL;
    return FIELD(BYTE *, s, 0x30C) == c && FIELD(DWORD, s, 0x1FC) & 8 ? s : NULL;
}

/* A droideka is a unit of another kind. It has the same fields in the same
 * places up to its health, but no class or weapons like a soldier's. */
static BYTE *living_unit(BYTE *c, int *droideka)
{
    BYTE *part = FIELD(BYTE *, c, 0x148), *s = part - 0x240;
    *droideka = part && FIELD(void *, part, 0) == VA(DROIDEKA_VTABLE);
    if (!*droideka)
        return living_soldier(c);
    return FIELD(BYTE *, s, 0x30C) == c && FIELD(DWORD, s, 0x1FC) & 8 ? s : NULL;
}

/* In a vehicle or a gun turret, or steering a droid. */
static int riding(const BYTE *c) { return FIELD(DWORD, c, 0x14C) || FIELD(DWORD, c, 0x150); }

/* The nine awards by number. Five of them unlock a weapon that soldiers carry
 * from the start, but can only take in hand once they have the award. A gift is
 * the award plus that switch, which the game sends to the player like any
 * other. */
enum { GUNSLINGER, TECHNICIAN = 3, ENDURANCE = 6, GUARDIAN, WAR_HERO, AWARDS };
#define BIT(award) ((WORD)(1 << (award)))
#define ALL_AWARDS (BIT(AWARDS) - 1)
#define WEAPON_AWARDS (BIT(GUNSLINGER) | BIT(1) | BIT(2) | BIT(4) | BIT(5))
/* Two more things to wish for, which depend on the class: */
#define CLASS_WEAPON BIT(AWARDS)
#define ALL_USEFUL BIT(AWARDS + 1)

static struct {
    WORD life, map;      /* what was given for one life, and until the map ends */
    WORD not;            /* taken away again from the class's own */
    WORD pinned;         /* awards that would outlast a death */
    WORD drop;           /* to be taken away once they are on foot */
    const BYTE *soldier; /* the one that has it all, and its class: */
    const BYTE *class;   /* a class change on foot may reuse the soldier */
} gifts[64];

/* The slot of the best weapon that one of the awards unlocks or, with offset
 * 0x1D4, replaces, or -1. The pistol only counts if there is nothing better. */
static int weapon_slot(const BYTE *soldier, int offset, WORD awards, int *award)
{
    const BYTE *class = FIELD(const BYTE *, soldier, 0x440);
    int found = -1;
    for (int i = 0; i < 8 && i < FIELD(signed char, class, 0x790); i++) {
        const BYTE *weapon = FIELD(const BYTE *, soldier, 0x720 + 4 * i);
        if (!weapon || FIELD(BYTE, class, 0x788 + i) != 0)
            continue;
        int a = FIELD(short, FIELD(const BYTE *, weapon, 0x64), offset);
        if (a >= 0 && a < AWARDS && awards & BIT(a) && (found < 0 || *award == GUNSLINGER))
            found = i, *award = a;
    }
    return found;
}

static int useful(const BYTE *s, int droideka, int award)
{
    if (droideka || award == ENDURANCE)
        return award == ENDURANCE;
    if (award == TECHNICIAN)
        return 1;
    if (award == GUARDIAN || award == WAR_HERO) { /* no effect for heroes */
        const BYTE *class = FIELD(const BYTE *, s, 0x440);
        return !(FIELD(BYTE, class, 0x328) & 2 || FIELD(BYTE, class, 0x6C8) & 0x20);
    }
    int a;
    return weapon_slot(s, 0x1D2, BIT(award), &a) >= 0;
}

/* The awards that a wish comes down to for this soldier. */
static WORD awards_for(int i, const BYTE *s, int droideka, WORD wish)
{
    WORD all = 0, own = 0;
    int a;
    for (a = 0; a < AWARDS; a++)
        if (useful(s, droideka, a))
            all |= BIT(a);
    if (wish & ALL_USEFUL)
        own = all;
    else if (wish & CLASS_WEAPON && !droideka && weapon_slot(s, 0x1D2, ALL_AWARDS, &a) >= 0)
        own = BIT(a);
    return (own & ~gifts[i].not) | (all & wish);
}

static int take_in_hand(BYTE *s, int slot)
{
    int held = FIELD(signed char, s, 0x740);
    if (held == slot)
        return 1;
    if (held < 0 || held >= 8)
        return 0;
    BYTE *old = FIELD(BYTE *, s, 0x720 + 4 * held), *new = FIELD(BYTE *, s, 0x720 + 4 * slot);
    if (!old || !new)
        return 0;
    typedef void(__attribute__((thiscall)) * raise)(void *weapon, int channel, int quiet);
    int raised = FIELD(DWORD, old, 0xAC) & 4;
    if (raised)
        FIELD(raise, FIELD(BYTE *, old, 0), 0x78)(old, 0, 0);
    FIELD(signed char, s, 0x740) = (signed char)slot;
    if (raised) {
        FIELD(raise, FIELD(BYTE *, new, 0), 0x74)(new, 0, 0);
        FIELD(float, s, 0x760) = 0; /* no longer zoomed in */
        FIELD(BYTE, s, 0x3A0) = 0;
    }
    return 1;
}

/* When an award was earned: a death within 30 seconds of it does not end it. */
static void earned(BYTE *medals, int award, float when) { FIELD(float, medals, 0x28 + 4 * award) = when; }

/* Lets the next death end what is no longer meant to last until the map ends. */
static void unpin(int i, BYTE *medals)
{
    for (int a = 0; a < AWARDS; a++) {
        WORD reasons = BIT(a) | ALL_USEFUL | (WEAPON_AWARDS & BIT(a) ? CLASS_WEAPON : 0);
        if (gifts[i].pinned & BIT(a) && (!(gifts[i].map & reasons) || (gifts[i].not & BIT(a) && !(gifts[i].map & BIT(a))))) {
            earned(medals, a, -1000.0f);
            gifts[i].pinned &= (WORD)~BIT(a);
        }
    }
}

/* Gives the awards. Returns those that must wait until the player is on foot. */
static WORD give(int i, BYTE *c, BYTE *s, int droideka, WORD awards, WORD until_map_ends)
{
    BYTE *medals = FIELD(BYTE *, c, 0x1A0);
    WORD wait = 0;
    /* Given to somebody at the wheel, it makes the vehicle lose health for good. */
    if (awards & BIT(TECHNICIAN) && riding(c) && !(FIELD(WORD, medals, 0x4C) & BIT(TECHNICIAN)))
        wait = BIT(TECHNICIAN);
    for (int a = 0; a < AWARDS; a++) {
        if (!(awards & ~wait & BIT(a)))
            continue;
        FIELD(short, medals, 0x16 + 2 * a) = *(const short *)VA(AWARDS_NEEDED + 12 * a);
        earned(medals, a, until_map_ends & BIT(a) ? 1e30f : -1000.0f);
        if (until_map_ends & BIT(a))
            gifts[i].pinned |= BIT(a);
        FIELD(WORD, medals, 0x4C) |= BIT(a);
    }
    int award, slot = droideka ? -1 : weapon_slot(s, 0x1D2, awards, &award);
    if (slot >= 0 && (riding(c) || !take_in_hand(s, slot)))
        wait |= BIT(award);
    return wait;
}

static void done(int i, const BYTE *s, int droideka)
{
    gifts[i].soldier = s;
    gifts[i].class = droideka ? NULL : FIELD(const BYTE *, s, 0x440);
}

static WORD wish_for(const char *what)
{
    if (strcmp(what, "weapon") == 0)
        return CLASS_WEAPON;
    if (strcmp(what, "all") == 0)
        return ALL_USEFUL;
    return what[0] >= '0' && what[0] < '0' + AWARDS && !what[1] ? BIT(what[0] - '0') : 0;
}

void game_award(int slot, const char *what, int until_map_ends, char *out)
{
    int i = slot - 1, droideka = 0;
    BYTE *c = character(i), *s = c ? living_unit(c, &droideka) : NULL;
    BYTE *medals = c ? FIELD(BYTE *, c, 0x1A0) : NULL;
    WORD wish = wish_for(what);
    if (!medals) {
        strcpy(out, "gone");
        return;
    }
    if (!wish) {
        strcpy(out, "none");
        return;
    }
    if (!until_map_ends && !s) {
        strcpy(out, "dead");
        return;
    }
    WORD not = gifts[i].not;
    gifts[i].not = wish & ALL_USEFUL ? 0 : not & ~(wish & CLASS_WEAPON ? WEAPON_AWARDS : wish);
    WORD awards = s ? awards_for(i, s, droideka, wish) : 0;
    if (!until_map_ends && !awards) {
        gifts[i].not = not;
        strcpy(out, "none");
        return;
    }
    /* The last gift counts: one life ends the same gift for the whole map. */
    if (until_map_ends) {
        gifts[i].map |= wish;
        gifts[i].life &= (WORD)~wish;
    } else {
        gifts[i].map = wish & ALL_USEFUL ? 0 : gifts[i].map & ~wish;
        gifts[i].life |= wish;
    }
    unpin(i, medals);
    gifts[i].drop &= (WORD)~awards;
    if (!awards) {
        strcpy(out, "later");
        return;
    }
    WORD wait = give(i, c, s, droideka, awards, awards_for(i, s, droideka, gifts[i].map));
    if (wait)
        gifts[i].soldier = NULL; /* the rest follows in game_award_step */
    else if (gifts[i].soldier != s)
        done(i, s, droideka);
    strcpy(out, awards == BIT(TECHNICIAN) && wait ? "later" : "given");
}

static void take(BYTE *c, BYTE *s, int droideka, WORD awards)
{
    BYTE *medals = FIELD(BYTE *, c, 0x1A0);
    if (s && !droideka) {
        int own, held = FIELD(signed char, s, 0x740);
        for (int a = 0; held >= 0 && a < AWARDS; a++)
            if (awards & BIT(a) && weapon_slot(s, 0x1D2, BIT(a), &own) == held) {
                int plain = weapon_slot(s, 0x1D4, BIT(a), &own);
                take_in_hand(s, plain >= 0 ? plain : 0); /* the rocket launcher replaces nothing */
                break;
            }
        /* The game sets these to 340 seconds and never counts that down. */
        if (awards & BIT(WAR_HERO) && FIELD(float, s, 0xF28) > 300)
            FIELD(float, s, 0xF28) = 0;
        if (awards & BIT(GUARDIAN) && FIELD(float, s, 0xF30) > 300)
            FIELD(float, s, 0xF30) = 0;
    }
    for (int a = 0; a < AWARDS; a++)
        if (awards & BIT(a)) {
            FIELD(short, medals, 0x16 + 2 * a) = 0;
            earned(medals, a, 0);
        }
    FIELD(WORD, medals, 0x4C) &= (WORD)~awards;
}

void game_unaward(int slot, const char *what, char *out)
{
    int i = slot - 1, droideka = 0;
    BYTE *c = character(i), *s = c ? living_unit(c, &droideka) : NULL;
    BYTE *medals = c ? FIELD(BYTE *, c, 0x1A0) : NULL;
    WORD wish = wish_for(what);
    if (!medals) {
        strcpy(out, "gone");
        return;
    }
    WORD awards = wish & ALL_USEFUL ? ALL_AWARDS : wish & ALL_AWARDS;
    WORD has = FIELD(WORD, medals, 0x4C) & awards & ~gifts[i].drop;
    WORD given = gifts[i].life | gifts[i].map;
    if (given & ALL_USEFUL)
        given |= ALL_AWARDS & ~gifts[i].not;
    else if (given & CLASS_WEAPON)
        given |= WEAPON_AWARDS & ~gifts[i].not;
    if (!has && !(given & awards)) {
        strcpy(out, "none");
        return;
    }
    if (wish & ALL_USEFUL)
        gifts[i].life = gifts[i].map = gifts[i].not = 0;
    else {
        gifts[i].life &= (WORD)~awards;
        gifts[i].map &= (WORD)~awards;
        gifts[i].not |= awards;
    }
    unpin(i, medals);
    if (has && s && riding(c)) {
        gifts[i].drop |= has; /* or the vehicle would keep the effect */
        strcpy(out, "later");
    } else {
        take(c, s, droideka, awards);
        strcpy(out, "taken");
    }
}

void game_award_step(void)
{
    if (game_ended() || !teams_exist()) {
        memset(gifts, 0, sizeof gifts);
        return;
    }
    if (!game_ready())
        return;
    for (int i = 0; i < 64; i++) {
        if (!(gifts[i].life | gifts[i].map | gifts[i].drop | gifts[i].not))
            continue;
        int droideka = 0;
        BYTE *c = character(i), *s = c ? living_unit(c, &droideka) : NULL;
        if (!c || !FIELD(BYTE *, c, 0x1A0)) {
            memset(&gifts[i], 0, sizeof gifts[i]);
            continue;
        }
        if (!s) {
            gifts[i].life = 0;
            gifts[i].soldier = NULL;
            if (!gifts[i].map)
                gifts[i].not = 0;
        }
        if (gifts[i].drop && (!s || !riding(c))) {
            take(c, s, droideka, gifts[i].drop);
            gifts[i].drop = 0;
        }
        if (s && (gifts[i].soldier != s || (!droideka && gifts[i].class != FIELD(const BYTE *, s, 0x440)))) {
            WORD map = awards_for(i, s, droideka, gifts[i].map), awards = awards_for(i, s, droideka, gifts[i].life) | map;
            if (!give(i, c, s, droideka, awards, map))
                done(i, s, droideka);
        }
    }
}

/* The same two calls as the game's Lua KillObject, but nobody gets the kill. */
void game_kill(int slot, char *out)
{
    static const BYTE nobody[28];
    int droideka = 0;
    BYTE *c = character(slot - 1), *s = c ? living_unit(c, &droideka) : NULL;
    if (!s) {
        strcpy(out, c ? "dead" : "gone");
        return;
    }
    BYTE *health = s + 0x140;
    memset(health + 0x24, 0, sizeof nobody); /* who hurt them last */
    void *this = health, *set_health = VA(SET_HEALTH);
    const void *who = nobody;
    DWORD a, d;
    __asm__ volatile("xorps %%xmm1, %%xmm1\n\tpushl %4\n\tpushl $1\n\tcall *%3"
                     : "+c"(this), "=a"(a), "=d"(d)
                     : "S"(set_health), "D"(who)
                     : "memory", "cc");
    typedef void(__attribute__((thiscall)) * destroy)(void *);
    FIELD(destroy, FIELD(BYTE *, health, 0), 4)(health);
    strcpy(out, "killed");
}

/* Each side has one hero. The game unlocks it at a score and offers it to its
 * best player, who has 30 seconds to accept. An offer of ours sets the same
 * fields for a player of our choice. All of them are arrays indexed by side,
 * where 0 is unused. */
#define HEROES_ON 0x01E6439F       /* BYTE, the setting; players read it on joining */
#define HERO_UNLOCKED 0x01E6439C   /* BYTE */
#define HERO_OFFERED_TO 0x01E64378 /* int, player index or -1; stays while the hero lives */
#define HERO_PLAYER 0x01E643A0     /* int, who accepted or is the hero, or -1 */
#define HERO_OFFERED_AT 0x01E64390 /* DWORD, in STEPS; 0 when no offer is running */
#define HERO_ENDED_AT 0x01E6436C   /* DWORD, in STEPS; 0 if there was none yet */
#define HERO_REFUSED 0x01ECF09C    /* BYTE, one every 0x208 bytes per player */
#define PER_SIDE(type, va) ((volatile type *)VA(va))

static struct {
    BYTE active, was_unlocked;
    int player;
} heroes[3];

static BYTE other_hero[64]; /* the side a player waiting for one is on, or 0 */

static BYTE *hero_class(int side)
{
    const BYTE *team = (*(BYTE **const *)VA(TEAMS))[side];
    if (!team || FIELD(int, team, 0x4C) < 1)
        return NULL;
    for (int i = 0; i < FIELD(int, team, 0x48); i++) {
        BYTE *class = FIELD(BYTE *const *, team, 0x50)[i];
        if (class && FIELD(BYTE, class, 0x328) & 2)
            return class;
    }
    return NULL;
}

static void clear_hero(int side)
{
    PER_SIDE(int, HERO_OFFERED_TO)[side] = -1;
    PER_SIDE(int, HERO_PLAYER)[side] = -1;
    PER_SIDE(DWORD, HERO_OFFERED_AT)[side] = 0;
}

void game_hero(int slot, char *out)
{
    int i = slot - 1;
    BYTE *c = character(i);
    if (!c) {
        strcpy(out, "gone");
        return;
    }
    if (!*(const volatile BYTE *)VA(HEROES_ON)) {
        strcpy(out, "off");
        return;
    }
    int side = FIELD(int, c, 0x134);
    if ((side != 1 && side != 2) || !hero_class(side)) {
        strcpy(out, "none");
        return;
    }
    if (PER_SIDE(int, HERO_PLAYER)[side] != -1 || PER_SIDE(int, HERO_OFFERED_TO)[side] != -1) {
        strcpy(out, "taken"); /* has a hero, or somebody is being asked */
        return;
    }

    BYTE was_unlocked = PER_SIDE(BYTE, HERO_UNLOCKED)[side];
    PER_SIDE(BYTE, HERO_UNLOCKED)[side] = 1;
    ((BYTE *)VA(HERO_REFUSED))[i * 0x208] = 0;
    PER_SIDE(int, HERO_OFFERED_TO)[side] = i;
    PER_SIDE(DWORD, HERO_OFFERED_AT)[side] = *(const volatile DWORD *)VA(STEPS);
    heroes[side].active = 1;
    heroes[side].was_unlocked = was_unlocked;
    heroes[side].player = i;
    other_hero[i] = 0;
    int droideka;
    strcpy(out, living_unit(c, &droideka) ? "offered" : "accepted"); /* the game accepts for the dead */
}

/* The other side's hero has no offer. The player's next life, or this one if
 * they are on foot, is made with that hero's class while they stay on their own
 * side. Players' games load no more than the two heroes of the map, and crash
 * on any other. */
#define SPAWN 0x00451B70        /* thiscall(character, matrix) */
#define CHANGE_CLASS 0x004516C0 /* thiscall(character, class number), alive only */
#define HERO_SINCE 0x01E6435C   /* DWORD */
#define HERO_NEWS 0x01E66034    /* BYTE */

typedef DWORD(__attribute__((thiscall)) * spawn_fn)(BYTE *, const void *);

void *spawn_rest __asm__("spawn_rest");
__attribute__((naked)) static void spawn_original(void)
{
    __asm__("pushl %ebx\n\t" /* the first six bytes */
            "movl %esp, %ebx\n\t"
            "subl $8, %esp\n\t"
            "jmp *spawn_rest");
}

static DWORD __attribute__((thiscall)) spawn(BYTE *c, const void *matrix)
{
    spawn_fn original = (spawn_fn)(void *)spawn_original;
    int i = FIELD(int, c, 0x130), side = FIELD(int, c, 0x134);
    BYTE *class = NULL;
    if (i >= 0 && i < 64 && other_hero[i] && other_hero[i] == side && !FIELD(void *, c, 0x148))
        class = hero_class(3 - side);
    if (!class)
        return original(c, matrix);

    int number = FIELD(int, c, 0x13C);
    BYTE *chosen = FIELD(BYTE *, c, 0x140);
    /* The game takes any hero for the one of the player's own side. */
    DWORD offered = PER_SIDE(DWORD, HERO_OFFERED_AT)[side], ended = PER_SIDE(DWORD, HERO_ENDED_AT)[side];
    DWORD since = PER_SIDE(DWORD, HERO_SINCE)[side];
    BYTE news = PER_SIDE(BYTE, HERO_NEWS)[side];
    FIELD(int, c, 0x13C) = 0; /* the class isn't checked when its number is 0 */
    FIELD(BYTE *, c, 0x140) = class;
    DWORD result = original(c, matrix);
    FIELD(int, c, 0x13C) = number;
    FIELD(BYTE *, c, 0x140) = chosen;
    PER_SIDE(DWORD, HERO_OFFERED_AT)[side] = offered;
    PER_SIDE(DWORD, HERO_ENDED_AT)[side] = ended;
    PER_SIDE(DWORD, HERO_SINCE)[side] = since;
    PER_SIDE(BYTE, HERO_NEWS)[side] = news;
    if (FIELD(void *, c, 0x148))
        other_hero[i] = 0; /* for one life */
    return result;
}

static void other_hero_init(void)
{
    spawn_rest = VA(SPAWN + 6);
    jump_to(SPAWN, (void *)spawn);
}

void game_other_hero(int slot, char *out)
{
    int i = slot - 1;
    BYTE *c = character(i);
    if (!c) {
        strcpy(out, "gone");
        return;
    }
    if (!*(const volatile BYTE *)VA(HEROES_ON)) {
        strcpy(out, "off");
        return;
    }
    int side = FIELD(int, c, 0x134);
    if ((side != 1 && side != 2) || !hero_class(side) || !hero_class(3 - side)) {
        strcpy(out, "none");
        return;
    }
    if (PER_SIDE(int, HERO_PLAYER)[side] == i || PER_SIDE(int, HERO_OFFERED_TO)[side] == i ||
        (FIELD(void *, c, 0x148) && FIELD(BYTE, c, 0x165))) {
        strcpy(out, "hero"); /* is one, or has their own side's coming */
        return;
    }
    other_hero[i] = (BYTE)side;
    if (living_soldier(c) && !riding(c))
        ((void(__attribute__((thiscall)) *)(BYTE *, int))VA(CHANGE_CLASS))(c, 0);
    strcpy(out, other_hero[i] ? "later" : "now");
}

static void other_hero_step(void)
{
    if (game_ended() || !teams_exist()) {
        memset(other_hero, 0, sizeof other_hero);
        return;
    }
    if (!game_ready())
        return;
    for (int i = 0; i < 64; i++) {
        BYTE *c = other_hero[i] ? character(i) : NULL;
        if (other_hero[i] && (!c || FIELD(int, c, 0x134) != other_hero[i]))
            other_hero[i] = 0; /* left, or changed sides */
    }
}

void game_hero_step(void)
{
    other_hero_step();
    /* The game forgets a player who leaves during an offer, or whose map ends,
     * but not the offer's time. It would then time out an offer to player -1 and
     * overwrite part of its own clock. */
    for (int side = 1; side <= 2; side++)
        if (PER_SIDE(int, HERO_OFFERED_TO)[side] == -1 && PER_SIDE(DWORD, HERO_OFFERED_AT)[side])
            PER_SIDE(DWORD, HERO_OFFERED_AT)[side] = 0;
    if (game_ended() || !teams_exist()) {
        memset(heroes, 0, sizeof heroes);
        return;
    }
    if (!game_ready())
        return;
    for (int side = 1; side <= 2; side++) {
        if (!heroes[side].active)
            continue;
        int i = heroes[side].player;
        int mine = PER_SIDE(int, HERO_OFFERED_TO)[side] == i || PER_SIDE(int, HERO_PLAYER)[side] == i;
        BYTE *c = character(i);
        if (c && FIELD(int, c, 0x134) == side && mine)
            continue; /* thinking about it, or being the hero */
        if (mine)
            clear_hero(side); /* left the side, which the game doesn't notice */
        heroes[side].active = 0;
        /* Nobody was the hero: the side earns it the normal way again. */
        if (!heroes[side].was_unlocked && !PER_SIDE(DWORD, HERO_ENDED_AT)[side] &&
            PER_SIDE(int, HERO_OFFERED_TO)[side] == -1 && PER_SIDE(int, HERO_PLAYER)[side] == -1)
            PER_SIDE(BYTE, HERO_UNLOCKED)[side] = 0;
    }
}

void game_live_map(int units, char *out, size_t size)
{
    char code[64];
    int n = sprintf(code, "return SwbfMap and SwbfMap(%s)", units ? "true" : "false");
    int err = game_lua(code, (size_t)n, out, size);
    if (!err && !*out && (err = game_lua(LIVE_MAP, sizeof LIVE_MAP - 1, out, size)) == 0)
        err = game_lua(code, (size_t)n, out, size);
    if (err) {
        log_line("live map: %s", out);
        strcpy(out, "error");
    }
}

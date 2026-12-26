/* Everything that depends on the exact build of BattlefrontII.exe.
 *
 * Tried on the real game: the console, the map list, ending a match. NOT YET
 * TRIED: chat, the join password and the two vote patches. The addresses and patches come from
 * SWBF2Admin's RconServer by Jan "LeKeks" Weigelt, Yoni and AsLan (GPL-3.0,
 * https://github.com/jweigelt/swbf2admin). They are for the GOG build with the
 * checksum below, whose admin-password and password addresses afrowebster
 * found independently. On any other build nothing here is used. */
#include "plugin.h"

#include <stdarg.h>
#include <stdio.h>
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

int game_lua(const char *code, size_t len)
{
    void *L = *(void **)VA(LUA_STATE);
    int(__cdecl * load)(void *, const char *, size_t, const char *) = VA(LUA_LOADBUFFER);
    int(__cdecl * call)(void *, int, int, int) = VA(LUA_PCALL);
    if (!L)
        return -1;
    int err = load(L, code, len, "remote console");
    return err ? err : call(L, 0, 0, 0);
}

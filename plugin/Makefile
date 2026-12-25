# Builds the 32-bit plugin with MinGW-w64 (package gcc-mingw-w64-i686).
CC = i686-w64-mingw32-gcc
CFLAGS = -O2 -Wall -Wextra -Wno-cast-function-type -std=gnu11
LINK = -static -s
LIBS = -lws2_32 -ladvapi32 -luser32
OUT = build

all: $(OUT)/dinput8.dll

$(OUT)/dinput8.dll: main.c rcon.c game.c plugin.h dinput8.def
	mkdir -p $(OUT)
	$(CC) $(CFLAGS) -shared -o $@ main.c rcon.c game.c dinput8.def $(LINK) $(LIBS) -Wl,--enable-stdcall-fixup

# The same plugin around a pretend game, to test it under Wine.
test: $(OUT)/test/GameData/BattlefrontII.exe $(OUT)/test/dinput8.dll

$(OUT)/test/dinput8.dll: main.c rcon.c test/fake_game.c plugin.h dinput8.def
	mkdir -p $(OUT)/test
	$(CC) $(CFLAGS) -I. -shared -o $@ main.c rcon.c test/fake_game.c dinput8.def $(LINK) $(LIBS) -Wl,--enable-stdcall-fixup

$(OUT)/test/GameData/BattlefrontII.exe: test/fake_exe.c
	mkdir -p $(OUT)/test/GameData
	$(CC) $(CFLAGS) -o $@ test/fake_exe.c $(LINK) -ldinput8 -ld3dx9_43 $(LIBS)

clean:
	rm -rf $(OUT)

.PHONY: all test clean

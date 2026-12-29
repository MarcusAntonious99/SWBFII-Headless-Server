# Builds the 32-bit plugin with MinGW-w64 (package gcc-mingw-w64-i686).
CC = i686-w64-mingw32-gcc
CFLAGS = -O2 -Wall -Wextra -Wno-cast-function-type -std=gnu11
LINK = -static -s
LIBS = -lws2_32 -ladvapi32 -luser32
OUT = build

all: $(OUT)/dinput8.dll $(OUT)/addon/dinput8.dll

$(OUT)/dinput8.dll: main.c net.c proxy.c rcon.c game.c plugin.h proxy.h dinput8.def
	mkdir -p $(OUT)
	$(CC) $(CFLAGS) -shared -o $@ main.c net.c proxy.c rcon.c game.c dinput8.def $(LINK) $(LIBS) -Wl,--enable-stdcall-fixup

# The add-on for players outside the server's network.
$(OUT)/addon/dinput8.dll: addon/addon.c proxy.c proxy.h dinput8.def
	mkdir -p $(OUT)/addon
	$(CC) $(CFLAGS) -shared -o $@ addon/addon.c proxy.c dinput8.def $(LINK) $(LIBS) -Wl,--enable-stdcall-fixup

# What they download.
zip: $(OUT)/addon/dinput8.dll
	cp addon/swbf2-server.txt $(OUT)/addon/
	sed 's/$$/\r/' addon/README.txt > $(OUT)/addon/README.txt
	sed 's/$$/\r/' ../LICENSE > $(OUT)/addon/LICENSE.txt
	rm -f $(OUT)/swbf2-tailscale-addon.zip
	cd $(OUT)/addon && zip -q ../swbf2-tailscale-addon.zip dinput8.dll swbf2-server.txt README.txt LICENSE.txt

# The same plugin around a pretend game, to test it under Wine.
test: $(OUT)/test/GameData/BattlefrontII.exe $(OUT)/test/dinput8.dll

$(OUT)/test/dinput8.dll: main.c net.c proxy.c rcon.c test/fake_game.c plugin.h proxy.h dinput8.def
	mkdir -p $(OUT)/test
	$(CC) $(CFLAGS) -I. -shared -o $@ main.c net.c proxy.c rcon.c test/fake_game.c dinput8.def $(LINK) $(LIBS) -Wl,--enable-stdcall-fixup

$(OUT)/test/GameData/BattlefrontII.exe: test/fake_exe.c
	mkdir -p $(OUT)/test/GameData
	$(CC) $(CFLAGS) -o $@ test/fake_exe.c $(LINK) -ldinput8 -ld3dx9_43 $(LIBS)

clean:
	rm -rf $(OUT)

.PHONY: all zip test clean

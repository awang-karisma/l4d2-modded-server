#pragma semicolon 1
#pragma newdecls required

#include <sourcemod>

#define TEAM_SURVIVOR 2
#define TEAM_INFECTED 3

public Plugin myinfo =
{
	name = "L4D2 Panel Bridge",
	author = "karisma.id",
	description = "Bridges Left 4 Dead 2 gameplay statistics, runtime configuration, dynamic command discovery, and player state to the panel supervisor",
	version = "1.4.0",
	url = "https://karisma.id"
};

static int g_iSessionCounter = 0;

enum struct PlayerStats
{
	int common;
	int headshots;
	int smoker;
	int boomer;
	int hunter;
	int spitter;
	int jockey;
	int charger;
	int tank;
	int witch;
	int medkits;
	int pills;
	int adrenaline;
	int defibs;
	int incaps;
	int deaths;
	int ff_damage;
	int revives;
	int finales;
}

static PlayerStats g_Stats[MAXPLAYERS + 1];
static ConVar g_FriendlyFireNoticeDelay;
static int g_FriendlyFireDamage[MAXPLAYERS + 1][MAXPLAYERS + 1];
static float g_FriendlyFireDeadline[MAXPLAYERS + 1][MAXPLAYERS + 1];
static Handle g_FriendlyFireTimer[MAXPLAYERS + 1][MAXPLAYERS + 1];

public void OnPluginStart()
{
	g_FriendlyFireNoticeDelay = CreateConVar("l4d2_panel_ff_notice_delay", "5", "Seconds of quiet before a friendly-fire notice; 0 disables chat notices.", _, true, 0.0);
	g_FriendlyFireNoticeDelay.AddChangeHook(OnFriendlyFireDelayChanged);
	AutoExecConfig(true, "l4d2_panel_bridge");
	RegServerCmd("sm_panel_config", Command_PanelConfig);
	RegServerCmd("sm_panel_commands", Command_PanelCommands);
	RegServerCmd("sm_panel_players", Command_PanelPlayers);
	PrintToServer("[L4D2CFG/1] ready startup");
	HookEvent("infected_death", Event_InfectedDeath);
	HookEvent("player_death", Event_PlayerDeath);
	HookEvent("witch_killed", Event_WitchKilled);
	HookEvent("revive_success", Event_ReviveSuccess);
	HookEvent("finale_win", Event_FinaleWin);
	HookEvent("heal_success", Event_HealSuccess);
	HookEvent("pills_used", Event_PillsUsed);
	HookEvent("adrenaline_used", Event_AdrenalineUsed);
	HookEvent("defibrillator_used", Event_DefibrillatorUsed);
	HookEvent("player_incapacitated", Event_PlayerIncapacitated);
	HookEvent("player_hurt", Event_PlayerHurt);
	HookEvent("player_entered_checkpoint", Event_PlayerEnteredCheckpoint);
	CreateTimer(120.0, Timer_FlushAll, _, TIMER_REPEAT);
}

public void OnConfigsExecuted()
{
	PrintToServer("[L4D2CFG/1] ready runtime");
}

public void OnMapStart()
{
	ClearFriendlyFireNotices();
	g_iSessionCounter++;
	char map[PLATFORM_MAX_PATH];
	GetCurrentMap(map, sizeof(map));
	char hexMap[PLATFORM_MAX_PATH * 2 + 1];
	HexEncodeString(map, hexMap, sizeof(hexMap));
	PrintToServer("[L4D2STATS/2] mapstart %d %s", g_iSessionCounter, hexMap);
}

public void OnMapEnd()
{
	ClearFriendlyFireNotices();
	for (int client = 1; client <= MaxClients; client++)
	{
		if (IsClientInGame(client) && IsValidHumanClient(client))
		{
			FlushPlayerStats(client);
		}
	}
	if (g_iSessionCounter > 0)
	{
		PrintToServer("[L4D2STATS/2] mapend %d", g_iSessionCounter);
	}
}

public Action Command_PanelConfig(int args)
{
	// Without both safe identifiers there is no unambiguous response to emit.
	if (args < 3)
	{
		return Plugin_Handled;
	}

	char nonce[34], operation[8], name[64];
	GetCmdArg(1, nonce, sizeof(nonce));
	GetCmdArg(2, operation, sizeof(operation));
	GetCmdArg(3, name, sizeof(name));
	if (strlen(nonce) != 32 || !IsSafeConfigName(name))
	{
		return Plugin_Handled;
	}
	for (int i = 0; i < 32; i++)
	{
		if (!((nonce[i] >= '0' && nonce[i] <= '9') || (nonce[i] >= 'a' && nonce[i] <= 'f')))
		{
			return Plugin_Handled;
		}
	}

	bool isGet = StrEqual(operation, "get");
	bool isSet = StrEqual(operation, "set");
	char value[128];
	if ((!isGet && !isSet) || (isGet && args != 3) || (isSet && args != 4))
	{
		PrintConfigReply(nonce, name, "invalid", "-");
		return Plugin_Handled;
	}
	if (isSet)
	{
		char encoded[257];
		GetCmdArg(4, encoded, sizeof(encoded));
		if (!DecodeConfigValue(encoded, value, sizeof(value)))
		{
			PrintConfigReply(nonce, name, "invalid", "-");
			return Plugin_Handled;
		}
	}
	if (!IsAllowedConfigName(name))
	{
		PrintConfigReply(nonce, name, "denied", "-");
		return Plugin_Handled;
	}
	ConVar cvar = FindConVar(name);
	if (cvar == null)
	{
		PrintConfigReply(nonce, name, "missing", "-");
		return Plugin_Handled;
	}
	bool secret = StrEqual(name, "rcon_password") || StrEqual(name, "sv_password");
	if (isGet && secret)
	{
		PrintConfigReply(nonce, name, "denied", "-");
		return Plugin_Handled;
	}
	if (isSet)
	{
		cvar.SetString(value);
	}
	if (secret)
	{
		PrintConfigReply(nonce, name, "ok", "-");
		return Plugin_Handled;
	}

	// A spare byte distinguishes a complete 127-byte value from truncation.
	char actual[129];
	cvar.GetString(actual, sizeof(actual));
	int length = strlen(actual);
	if (length > 127)
	{
		PrintConfigReply(nonce, name, "invalid", "-");
		return Plugin_Handled;
	}
	char hex[255];
	static const char digits[] = "0123456789abcdef";
	for (int i = 0; i < length; i++)
	{
		int byte = actual[i] & 0xff;
		hex[i * 2] = digits[byte >> 4];
		hex[i * 2 + 1] = digits[byte & 15];
	}
	if (length == 0)
	{
		strcopy(hex, sizeof(hex), "-");
	}
	PrintConfigReply(nonce, name, "ok", hex);
	return Plugin_Handled;
}

static bool IsValidNonce(const char[] nonce)
{
	if (strlen(nonce) != 32)
	{
		return false;
	}
	for (int i = 0; i < 32; i++)
	{
		if (!((nonce[i] >= '0' && nonce[i] <= '9') || (nonce[i] >= 'a' && nonce[i] <= 'f')))
		{
			return false;
		}
	}
	return true;
}

static void HexEncodeString(const char[] input, char[] output, int maxlen)
{
	int len = strlen(input);
	if (len == 0)
	{
		strcopy(output, maxlen, "-");
		return;
	}
	static const char hexDigits[] = "0123456789abcdef";
	int outPos = 0;
	for (int i = 0; i < len && outPos + 2 < maxlen; i++)
	{
		int byteVal = input[i] & 0xFF;
		output[outPos++] = hexDigits[(byteVal >>> 4) & 0x0F];
		output[outPos++] = hexDigits[byteVal & 0x0F];
	}
	output[outPos] = '\0';
}

public Action Command_PanelCommands(int args)
{
	if (args < 1)
	{
		return Plugin_Handled;
	}
	char nonce[34];
	GetCmdArg(1, nonce, sizeof(nonce));
	if (!IsValidNonce(nonce))
	{
		return Plugin_Handled;
	}

	CommandIterator iter = new CommandIterator();
	if (iter == null)
	{
		return Plugin_Handled;
	}

	PrintToServer("[L4D2CMD/1] %s start", nonce);

	char name[64];
	char desc[256];
	char flagLetters[32];
	char pluginFile[PLATFORM_MAX_PATH];
	char hexDesc[513];
	char hexPlugin[PLATFORM_MAX_PATH * 2 + 1];
	int count = 0;

	while (iter.Next())
	{
		if (iter.ConVarFlags & FCVAR_HIDDEN)
		{
			continue;
		}

		iter.GetName(name, sizeof(name));
		iter.GetDescription(desc, sizeof(desc));
		int adminFlags = iter.AdminFlags;
		FlagBitsToString(adminFlags, flagLetters, sizeof(flagLetters));
		if (flagLetters[0] == '\0')
		{
			strcopy(flagLetters, sizeof(flagLetters), "-");
		}

		Handle plugin = iter.Plugin;
		if (plugin != null)
		{
			GetPluginFilename(plugin, pluginFile, sizeof(pluginFile));
		}
		else
		{
			strcopy(pluginFile, sizeof(pluginFile), "engine");
		}

		HexEncodeString(desc, hexDesc, sizeof(hexDesc));
		HexEncodeString(pluginFile, hexPlugin, sizeof(hexPlugin));

		PrintToServer("[L4D2CMD/1] %s item %s %d %s %s %s", nonce, name, adminFlags, flagLetters, hexDesc, hexPlugin);
		count++;
	}

	delete iter;
	PrintToServer("[L4D2CMD/1] %s done %d", nonce, count);
	return Plugin_Handled;
}

public Action Command_PanelPlayers(int args)
{
	if (args < 1)
	{
		return Plugin_Handled;
	}
	char nonce[34];
	GetCmdArg(1, nonce, sizeof(nonce));
	if (!IsValidNonce(nonce))
	{
		return Plugin_Handled;
	}

	PrintToServer("[L4D2PLY/1] %s start", nonce);

	int count = 0;
	for (int i = 1; i <= MaxClients; i++)
	{
		if (!IsClientInGame(i) || IsClientInKickQueue(i))
		{
			continue;
		}

		int userid = GetClientUserId(i);
		char name[MAX_NAME_LENGTH];
		GetClientName(i, name, sizeof(name));
		int team = GetClientTeam(i);
		bool alive = IsPlayerAlive(i);
		int health = alive ? GetClientHealth(i) : 0;
		bool isBot = IsFakeClient(i);

		char hexName[MAX_NAME_LENGTH * 2 + 1];
		HexEncodeUtf8Name(name, hexName, sizeof(hexName));

		char steam64[32];
		strcopy(steam64, sizeof(steam64), "-");
		if (!isBot && IsClientAuthorized(i))
		{
			char auth[32];
			if (GetClientAuthId(i, AuthId_SteamID64, auth, sizeof(auth), true) && strlen(auth) == 17 && auth[0] == '7')
			{
				bool digits = true;
				for (int j = 0; j < 17; j++)
				{
					if (auth[j] < '0' || auth[j] > '9')
					{
						digits = false;
						break;
					}
				}
				if (digits)
				{
					strcopy(steam64, sizeof(steam64), auth);
				}
			}
		}

		PrintToServer("[L4D2PLY/1] %s item %d %d %d %d %d %s %s", nonce, userid, team, alive ? 1 : 0, health, isBot ? 1 : 0, hexName, steam64);
		count++;
	}

	PrintToServer("[L4D2PLY/1] %s done %d", nonce, count);
	return Plugin_Handled;
}

static void PrintConfigReply(const char[] nonce, const char[] name, const char[] status, const char[] value)
{
	PrintToServer("[L4D2CFG/1] %s %s %s %s", nonce, name, status, value);
}

static bool IsSafeConfigName(const char[] name)
{
	int length = strlen(name);
	if (length == 0 || length >= 63)
	{
		return false;
	}
	for (int i = 0; i < length; i++)
	{
		if (!((name[i] >= 'a' && name[i] <= 'z') || (name[i] >= '0' && name[i] <= '9') || name[i] == '_'))
		{
			return false;
		}
	}
	return true;
}

static bool IsAllowedConfigName(const char[] name)
{
	static const char allowed[][] = {
		"hostname", "sv_region", "sv_steamgroup", "sv_steamgroup_exclusive",
		"z_difficulty", "sv_gametypes", "sv_consistency",
		"sv_allow_lobby_connect_only", "sv_cheats", "sv_alltalk", "sv_voiceenable",
		"sv_logbans", "sv_logecho", "sv_logfile", "sv_log_onefile",
		"rcon_password", "sv_password"
	};
	for (int i = 0; i < sizeof(allowed); i++)
	{
		if (StrEqual(name, allowed[i]))
		{
			return true;
		}
	}
	return false;
}

static int ConfigHexDigit(int c)
{
	if (c >= '0' && c <= '9') return c - '0';
	if (c >= 'a' && c <= 'f') return c - 'a' + 10;
	if (c >= 'A' && c <= 'F') return c - 'A' + 10;
	return -1;
}

static bool DecodeConfigValue(const char[] encoded, char[] value, int maxlen)
{
	if (StrEqual(encoded, "-"))
	{
		value[0] = '\0';
		return true;
	}
	int length = strlen(encoded);
	if (length == 0 || length % 2 != 0 || length / 2 >= maxlen)
	{
		return false;
	}
	int count = length / 2;
	for (int i = 0; i < count; i++)
	{
		int high = ConfigHexDigit(encoded[i * 2]);
		int low = ConfigHexDigit(encoded[i * 2 + 1]);
		if (high < 0 || low < 0) return false;
		int byte = (high << 4) | low;
		if (byte < 0x20 || byte == 0x7f) return false;
		value[i] = byte;
	}
	value[count] = '\0';

	// Reject malformed UTF-8, overlong forms, surrogates, and C1 controls.
	for (int i = 0; i < count;)
	{
		int first = value[i] & 0xff;
		if (first < 0x80) { i++; continue; }
		int width;
		if (first >= 0xc2 && first <= 0xdf) width = 2;
		else if (first >= 0xe0 && first <= 0xef) width = 3;
		else if (first >= 0xf0 && first <= 0xf4) width = 4;
		else return false;
		if (i + width > count) return false;
		int second = value[i + 1] & 0xff;
		if (second < 0x80 || second > 0xbf || (first == 0xc2 && second < 0xa0)
			|| (first == 0xe0 && second < 0xa0) || (first == 0xed && second > 0x9f)
			|| (first == 0xf0 && second < 0x90) || (first == 0xf4 && second > 0x8f)) return false;
		for (int j = 2; j < width; j++)
		{
			int continuation = value[i + j] & 0xff;
			if (continuation < 0x80 || continuation > 0xbf) return false;
		}
		i += width;
	}
	return true;
}

public void OnClientConnected(int client)
{
	PlayerStats empty;
	g_Stats[client] = empty;
	ClearClientFriendlyFireNotices(client);
}

public void OnClientDisconnect(int client)
{
	if (client >= 1 && client <= MaxClients)
	{
		ClearClientFriendlyFireNotices(client);
		// Client may still be valid at this point
		FlushPlayerStats(client);
	}
}

public void OnClientAuthorized(int client, const char[] auth)
{
	if (client < 1 || client > MaxClients || !IsClientConnected(client) || IsFakeClient(client))
	{
		return;
	}
	if (StrEqual(auth, "BOT"))
	{
		return;
	}
	EmitSeenEvent(client);
}

public void OnClientPostAdminCheck(int client)
{
	if (!IsValidHumanClient(client))
	{
		return;
	}
	EmitSeenEvent(client);
}

public void Event_InfectedDeath(Event event, const char[] name, bool dontBroadcast)
{
	int attacker = GetClientOfUserId(event.GetInt("attacker"));
	if (!IsValidHumanSurvivor(attacker))
	{
		return;
	}
	g_Stats[attacker].common++;
	if (event.GetBool("headshot"))
	{
		g_Stats[attacker].headshots++;
	}
}

public void Event_PlayerDeath(Event event, const char[] name, bool dontBroadcast)
{
	int victim = GetClientOfUserId(event.GetInt("userid"));
	if (victim < 1 || victim > MaxClients || !IsClientInGame(victim))
	{
		return;
	}

	int victimTeam = GetClientTeam(victim);

	// Survivor death tracking
	if (victimTeam == TEAM_SURVIVOR && IsValidHumanClient(victim))
	{
		g_Stats[victim].deaths++;
		return;
	}

	// SI kill tracking
	if (victimTeam != TEAM_INFECTED)
	{
		return;
	}
	int attacker = GetClientOfUserId(event.GetInt("attacker"));
	if (attacker == victim || !IsValidHumanSurvivor(attacker))
	{
		return;
	}

	// m_zombieClass: 1=smoker, 2=boomer, 3=hunter, 4=spitter, 5=jockey, 6=charger, 8=tank
	int zombieClass = GetEntProp(victim, Prop_Send, "m_zombieClass");
	switch (zombieClass)
	{
		case 1: g_Stats[attacker].smoker++;
		case 2: g_Stats[attacker].boomer++;
		case 3: g_Stats[attacker].hunter++;
		case 4: g_Stats[attacker].spitter++;
		case 5: g_Stats[attacker].jockey++;
		case 6: g_Stats[attacker].charger++;
		case 8: g_Stats[attacker].tank++;
	}
	if (event.GetBool("headshot"))
	{
		g_Stats[attacker].headshots++;
	}
}

public void Event_WitchKilled(Event event, const char[] name, bool dontBroadcast)
{
	int killer = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(killer))
	{
		return;
	}
	g_Stats[killer].witch++;
}

public void Event_ReviveSuccess(Event event, const char[] name, bool dontBroadcast)
{
	if (event.GetBool("ledge_hang"))
	{
		return;
	}

	int reviver = GetClientOfUserId(event.GetInt("userid"));
	int subject = GetClientOfUserId(event.GetInt("subject"));
	if (reviver == subject || !IsValidHumanSurvivor(reviver))
	{
		return;
	}
	if (subject < 1 || subject > MaxClients || !IsClientInGame(subject) || GetClientTeam(subject) != TEAM_SURVIVOR)
	{
		return;
	}

	g_Stats[reviver].revives++;
}

public void Event_FinaleWin(Event event, const char[] name, bool dontBroadcast)
{
	for (int client = 1; client <= MaxClients; client++)
	{
		if (IsValidHumanSurvivor(client) && IsPlayerAlive(client))
		{
			g_Stats[client].finales++;
			FlushPlayerStats(client);
		}
	}
}

public void Event_HealSuccess(Event event, const char[] name, bool dontBroadcast)
{
	int healer = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(healer))
	{
		return;
	}
	g_Stats[healer].medkits++;
}

public void Event_PillsUsed(Event event, const char[] name, bool dontBroadcast)
{
	int user = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(user))
	{
		return;
	}
	g_Stats[user].pills++;
}

public void Event_AdrenalineUsed(Event event, const char[] name, bool dontBroadcast)
{
	int user = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(user))
	{
		return;
	}
	g_Stats[user].adrenaline++;
}

public void Event_DefibrillatorUsed(Event event, const char[] name, bool dontBroadcast)
{
	int user = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(user))
	{
		return;
	}
	g_Stats[user].defibs++;
}

public void Event_PlayerIncapacitated(Event event, const char[] name, bool dontBroadcast)
{
	int victim = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(victim))
	{
		return;
	}
	g_Stats[victim].incaps++;
}

public void Event_PlayerHurt(Event event, const char[] name, bool dontBroadcast)
{
	int attacker = GetClientOfUserId(event.GetInt("attacker"));
	int victim = GetClientOfUserId(event.GetInt("userid"));
	int damage = event.GetInt("dmg_health");
	if (damage <= 0 || !IsValidHumanSurvivor(attacker) || victim == attacker
		|| victim < 1 || victim > MaxClients || !IsClientInGame(victim)
		|| GetClientTeam(victim) != TEAM_SURVIVOR)
	{
		return;
	}

	g_Stats[attacker].ff_damage += damage;
	float delay = g_FriendlyFireNoticeDelay.FloatValue;
	if (delay > 0.0)
	{
		float now = GetGameTime();
		AnnounceFriendlyFireIfDue(attacker, victim, now);
		if (g_FriendlyFireTimer[attacker][victim] == null)
		{
			g_FriendlyFireTimer[attacker][victim] = CreateTimer(delay, Timer_FriendlyFireNotice, attacker * (MAXPLAYERS + 1) + victim);
		}
		g_FriendlyFireDamage[attacker][victim] += damage;
		g_FriendlyFireDeadline[attacker][victim] = now + delay;
	}
}

public void OnFriendlyFireDelayChanged(ConVar convar, const char[] oldValue, const char[] newValue)
{
	ClearFriendlyFireNotices();
}

static void ClearFriendlyFireNotices()
{
	for (int attacker = 1; attacker <= MaxClients; attacker++)
	{
		for (int victim = 1; victim <= MaxClients; victim++)
		{
			ClearFriendlyFirePair(attacker, victim);
		}
	}
}

static void ClearClientFriendlyFireNotices(int client)
{
	for (int other = 1; other <= MaxClients; other++)
	{
		ClearFriendlyFirePair(client, other);
		ClearFriendlyFirePair(other, client);
	}
}

static void ClearFriendlyFirePair(int attacker, int victim)
{
	delete g_FriendlyFireTimer[attacker][victim];
	g_FriendlyFireDamage[attacker][victim] = 0;
}

static void AnnounceFriendlyFireIfDue(int attacker, int victim, float now)
{
	int damage = g_FriendlyFireDamage[attacker][victim];
	if (damage == 0 || now < g_FriendlyFireDeadline[attacker][victim])
	{
		return;
	}
	ClearFriendlyFirePair(attacker, victim);
	if (IsClientInGame(attacker) && IsClientInGame(victim))
	{
		PrintToChatAll("[Friendly Fire] %N hit %N for %d damage.", attacker, victim, damage);
	}
}

public Action Timer_FriendlyFireNotice(Handle timer, int pair)
{
	int attacker = pair / (MAXPLAYERS + 1);
	int victim = pair % (MAXPLAYERS + 1);
	g_FriendlyFireTimer[attacker][victim] = null;
	float now = GetGameTime();
	float remaining = g_FriendlyFireDeadline[attacker][victim] - now;
	if (remaining > 0.0)
	{
		g_FriendlyFireTimer[attacker][victim] = CreateTimer(remaining, Timer_FriendlyFireNotice, pair);
	}
	else
	{
		AnnounceFriendlyFireIfDue(attacker, victim, now);
	}
	return Plugin_Stop;
}

public void Event_PlayerEnteredCheckpoint(Event event, const char[] name, bool dontBroadcast)
{
	int client = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(client))
	{
		return;
	}
	FlushPlayerStats(client);
}

public Action Timer_FlushAll(Handle timer)
{
	for (int client = 1; client <= MaxClients; client++)
	{
		if (IsClientInGame(client) && IsValidHumanClient(client))
		{
			FlushPlayerStats(client);
		}
	}
	return Plugin_Continue;
}

static bool IsValidHumanClient(int client)
{
	return (client >= 1 && client <= MaxClients && IsClientInGame(client) && !IsFakeClient(client) && IsClientAuthorized(client));
}

static bool IsValidHumanSurvivor(int client)
{
	return (IsValidHumanClient(client) && GetClientTeam(client) == TEAM_SURVIVOR);
}

static void EmitSeenEvent(int client)
{
	char steam64[32];
	if (!GetClientAuthId(client, AuthId_SteamID64, steam64, sizeof(steam64), true))
	{
		return;
	}
	if (strlen(steam64) != 17 || steam64[0] != '7')
	{
		return;
	}

	char rawName[MAX_NAME_LENGTH];
	char hexName[MAX_NAME_LENGTH * 2 + 1];
	if (!GetClientName(client, rawName, sizeof(rawName)) || rawName[0] == '\0')
	{
		strcopy(hexName, sizeof(hexName), "-");
	}
	else
	{
		HexEncodeUtf8Name(rawName, hexName, sizeof(hexName));
	}

	PrintToServer("[L4D2STATS/2] seen %d %s %s", g_iSessionCounter, steam64, hexName);
}

static void FlushPlayerStats(int client)
{
	// Check if there's anything to flush
	PlayerStats empty;
	// Compare all fields - if all zero, skip
	if (g_Stats[client].common == 0 && g_Stats[client].headshots == 0 &&
		g_Stats[client].smoker == 0 && g_Stats[client].boomer == 0 &&
		g_Stats[client].hunter == 0 && g_Stats[client].spitter == 0 &&
		g_Stats[client].jockey == 0 && g_Stats[client].charger == 0 &&
		g_Stats[client].tank == 0 && g_Stats[client].witch == 0 &&
		g_Stats[client].medkits == 0 && g_Stats[client].pills == 0 &&
		g_Stats[client].adrenaline == 0 && g_Stats[client].defibs == 0 &&
		g_Stats[client].incaps == 0 && g_Stats[client].deaths == 0 &&
		g_Stats[client].ff_damage == 0 && g_Stats[client].revives == 0 &&
		g_Stats[client].finales == 0)
	{
		return;
	}

	// Need valid auth for stat recording
	if (!IsClientConnected(client) || !IsClientAuthorized(client) || IsFakeClient(client))
	{
		g_Stats[client] = empty;
		return;
	}

	char steam64[32];
	if (!GetClientAuthId(client, AuthId_SteamID64, steam64, sizeof(steam64), true))
	{
		g_Stats[client] = empty;
		return;
	}
	if (strlen(steam64) != 17 || steam64[0] != '7')
	{
		g_Stats[client] = empty;
		return;
	}

	char rawName[MAX_NAME_LENGTH];
	char hexName[MAX_NAME_LENGTH * 2 + 1];
	if (!GetClientName(client, rawName, sizeof(rawName)) || rawName[0] == '\0')
	{
		strcopy(hexName, sizeof(hexName), "-");
	}
	else
	{
		HexEncodeUtf8Name(rawName, hexName, sizeof(hexName));
	}

	PrintToServer("[L4D2STATS/2] flush %d %s %s %d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d",
		g_iSessionCounter, steam64, hexName,
		g_Stats[client].common,
		g_Stats[client].headshots,
		g_Stats[client].smoker,
		g_Stats[client].boomer,
		g_Stats[client].hunter,
		g_Stats[client].spitter,
		g_Stats[client].jockey,
		g_Stats[client].charger,
		g_Stats[client].tank,
		g_Stats[client].witch,
		g_Stats[client].medkits,
		g_Stats[client].pills,
		g_Stats[client].adrenaline,
		g_Stats[client].defibs,
		g_Stats[client].incaps,
		g_Stats[client].deaths,
		g_Stats[client].ff_damage,
		g_Stats[client].revives,
		g_Stats[client].finales);

	// Zero after flush
	g_Stats[client] = empty;
}

static void HexEncodeUtf8Name(const char[] input, char[] output, int maxlen)
{
	int len = strlen(input);
	int i = 0;
	int outPos = 0;
	int emittedBytes = 0;
	static const char hexDigits[] = "0123456789abcdef";

	while (i < len && emittedBytes < 127 && outPos + 2 < maxlen)
	{
		int b0 = input[i] & 0xFF;
		int seqLen = 0;

		if (b0 >= 0x01 && b0 <= 0x7F)
		{
			seqLen = 1;
		}
		else if (b0 >= 0xC2 && b0 <= 0xDF)
		{
			if (i + 1 < len)
			{
				int b1 = input[i + 1] & 0xFF;
				if ((b1 & 0xC0) == 0x80)
				{
					seqLen = 2;
				}
			}
		}
		else if (b0 >= 0xE0 && b0 <= 0xEF)
		{
			if (i + 2 < len)
			{
				int b1 = input[i + 1] & 0xFF;
				int b2 = input[i + 2] & 0xFF;
				bool validB1 = ((b1 & 0xC0) == 0x80);
				if (b0 == 0xE0 && b1 < 0xA0)
				{
					validB1 = false;
				}
				if (b0 == 0xED && b1 > 0x9F)
				{
					validB1 = false;
				}
				if (validB1 && (b2 & 0xC0) == 0x80)
				{
					seqLen = 3;
				}
			}
		}
		else if (b0 >= 0xF0 && b0 <= 0xF4)
		{
			if (i + 3 < len)
			{
				int b1 = input[i + 1] & 0xFF;
				int b2 = input[i + 2] & 0xFF;
				int b3 = input[i + 3] & 0xFF;
				bool validB1 = ((b1 & 0xC0) == 0x80);
				if (b0 == 0xF0 && b1 < 0x90)
				{
					validB1 = false;
				}
				if (b0 == 0xF4 && b1 > 0x8F)
				{
					validB1 = false;
				}
				if (validB1 && (b2 & 0xC0) == 0x80 && (b3 & 0xC0) == 0x80)
				{
					seqLen = 4;
				}
			}
		}

		if (seqLen == 0)
		{
			i++;
			continue;
		}
		if (emittedBytes + seqLen > 127 || outPos + (seqLen * 2) >= maxlen)
		{
			break;
		}

		for (int j = 0; j < seqLen; j++)
		{
			int byteVal = input[i + j] & 0xFF;
			output[outPos++] = hexDigits[(byteVal >>> 4) & 0x0F];
			output[outPos++] = hexDigits[byteVal & 0x0F];
		}

		emittedBytes += seqLen;
		i += seqLen;
	}

	if (outPos == 0)
	{
		strcopy(output, maxlen, "-");
	}
	else
	{
		output[outPos] = '\0';
	}
}

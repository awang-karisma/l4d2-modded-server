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
	version = "1.3.0",
	url = "https://karisma.id"
};

static int g_iSessionCounter = 0;

public void OnPluginStart()
{
	RegServerCmd("sm_panel_config", Command_PanelConfig);
	RegServerCmd("sm_panel_commands", Command_PanelCommands);
	RegServerCmd("sm_panel_players", Command_PanelPlayers);
	PrintToServer("[L4D2CFG/1] ready startup");
	HookEvent("infected_death", Event_InfectedDeath);
	HookEvent("player_death", Event_PlayerDeath);
	HookEvent("witch_killed", Event_WitchKilled);
	HookEvent("revive_success", Event_ReviveSuccess);
	HookEvent("finale_win", Event_FinaleWin);
}

public void OnConfigsExecuted()
{
	PrintToServer("[L4D2CFG/1] ready runtime");
}

public void OnMapStart()
{
	g_iSessionCounter++;
	char map[PLATFORM_MAX_PATH];
	GetCurrentMap(map, sizeof(map));
	char hexMap[PLATFORM_MAX_PATH * 2 + 1];
	HexEncodeString(map, hexMap, sizeof(hexMap));
	PrintToServer("[L4D2STATS/2] mapstart %d %s", g_iSessionCounter, hexMap);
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
	EmitStatEvent("seen", client, false);
}

public void OnClientPostAdminCheck(int client)
{
	if (!IsValidHumanClient(client))
	{
		return;
	}
	EmitStatEvent("seen", client, false);
}

public void Event_InfectedDeath(Event event, const char[] name, bool dontBroadcast)
{
	int attacker = GetClientOfUserId(event.GetInt("attacker"));
	if (!IsValidHumanSurvivor(attacker))
	{
		return;
	}
	bool headshot = event.GetBool("headshot");
	EmitStatEvent("common", attacker, headshot);
}

public void Event_PlayerDeath(Event event, const char[] name, bool dontBroadcast)
{
	int victim = GetClientOfUserId(event.GetInt("userid"));
	if (victim < 1 || victim > MaxClients || !IsClientInGame(victim) || GetClientTeam(victim) != TEAM_INFECTED)
	{
		return;
	}

	int attacker = GetClientOfUserId(event.GetInt("attacker"));
	if (attacker == victim || !IsValidHumanSurvivor(attacker))
	{
		return;
	}

	bool headshot = event.GetBool("headshot");
	EmitStatEvent("special", attacker, headshot);
}

public void Event_WitchKilled(Event event, const char[] name, bool dontBroadcast)
{
	int killer = GetClientOfUserId(event.GetInt("userid"));
	if (!IsValidHumanSurvivor(killer))
	{
		return;
	}
	EmitStatEvent("special", killer, false);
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

	EmitStatEvent("revive", reviver, false);
}

public void Event_FinaleWin(Event event, const char[] name, bool dontBroadcast)
{
	for (int client = 1; client <= MaxClients; client++)
	{
		if (IsValidHumanSurvivor(client) && IsPlayerAlive(client))
		{
			EmitStatEvent("finale", client, false);
		}
	}
}

static bool IsValidHumanClient(int client)
{
	return (client >= 1 && client <= MaxClients && IsClientInGame(client) && !IsFakeClient(client) && IsClientAuthorized(client));
}

static bool IsValidHumanSurvivor(int client)
{
	return (IsValidHumanClient(client) && GetClientTeam(client) == TEAM_SURVIVOR);
}

static void EmitStatEvent(const char[] kind, int client, bool headshot)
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

	int flag = headshot ? 1 : 0;
	PrintToServer("[L4D2STATS/2] %s %d %s %s %d", kind, g_iSessionCounter, steam64, hexName, flag);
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

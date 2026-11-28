#pragma semicolon 1
#pragma newdecls required

#include <sourcemod>

#define TEAM_SURVIVOR 2
#define TEAM_INFECTED 3

public Plugin myinfo =
{
	name = "L4D2 Panel Stats",
	author = "l4d2server",
	description = "Emits compact console stat events for the Go management panel",
	version = "1.0.0",
	url = ""
};

public void OnPluginStart()
{
	HookEvent("infected_death", Event_InfectedDeath);
	HookEvent("player_death", Event_PlayerDeath);
	HookEvent("witch_killed", Event_WitchKilled);
	HookEvent("revive_success", Event_ReviveSuccess);
	HookEvent("finale_win", Event_FinaleWin);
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
	PrintToServer("[L4D2STATS/1] %s %s %s %d", kind, steam64, hexName, flag);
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

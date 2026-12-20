#pragma semicolon 1
#pragma newdecls required

#include <sourcemod>

#define NAME_SIZE 64
#define ID_SIZE 33
#define CMD_SIZE 255
#define STEPS 9
#define DEPTH 12

public Plugin myinfo =
{
	name = "L4D2 Panel Menus",
	author = "karisma.id",
	description = "Configurable standalone menus for the L4D2 panel",
	version = "1.0.0",
	url = "https://karisma.id"
};

StringMap g_Menus;
StringMap g_Commands;
ArrayList g_GroupNames;
ArrayList g_GroupValues;
Menu g_Open[MAXPLAYERS + 1];
bool g_Direct[MAXPLAYERS + 1];
int g_Depth[MAXPLAYERS + 1];
char g_ID[MAXPLAYERS + 1][DEPTH][ID_SIZE];
char g_Category[MAXPLAYERS + 1][DEPTH][NAME_SIZE];
char g_Link[MAXPLAYERS + 1][DEPTH][NAME_SIZE];
char g_Item[MAXPLAYERS + 1][NAME_SIZE];
int g_Step[MAXPLAYERS + 1];
char g_Values[MAXPLAYERS + 1][STEPS][NAME_SIZE];
int g_Targets[MAXPLAYERS + 1][STEPS];
int g_Options[MAXPLAYERS + 1][STEPS];

public void OnAllPluginsLoaded()
{
	g_Menus = new StringMap();
	g_Commands = new StringMap();
	g_GroupNames = new ArrayList(ByteCountToCells(NAME_SIZE));
	g_GroupValues = new ArrayList(ByteCountToCells(NAME_SIZE));

	char path[PLATFORM_MAX_PATH];
	BuildPath(Path_SM, path, sizeof(path), "configs/panel_menus");
	DirectoryListing files = OpenDirectory(path);
	if (files != null)
	{
		char file[PLATFORM_MAX_PATH];
		FileType kind;
		while (files.GetNext(file, sizeof(file), kind))
		{
			int end = strlen(file) - 4;
			if (kind != FileType_File || end < 1 || !StrEqual(file[end], ".txt"))
			{
				continue;
			}
			file[end] = '\0';
			if (ValidID(file))
			{
				LoadMenuDefinition(path, file);
			}
		}
		delete files;
	}
	BuildPath(Path_SM, path, sizeof(path), "configs/adminmenu_grouping.txt");
	if (FileExists(path))
	{
		SMCParser parser = new SMCParser();
		parser.OnKeyValue = ReadGroup;
		int line;
		if (parser.ParseFile(path, line) != SMCError_Okay)
		{
			g_GroupNames.Clear();
			g_GroupValues.Clear();
			LogError("Invalid adminmenu_grouping.txt at line %d", line);
		}
		delete parser;
	}
}

public SMCResult ReadGroup(SMCParser parser, const char[] key, const char[] value, bool keyQuotes, bool valueQuotes)
{
	if (key[0] && strlen(key) < NAME_SIZE && ValidValue(value))
	{
		g_GroupNames.PushString(key);
		g_GroupValues.PushString(value);
	}
	return SMCParse_Continue;
}

bool ValidID(const char[] id)
{
	int length = strlen(id);
	if (length == 0 || length >= ID_SIZE || id[0] < 'a' || id[0] > 'z')
	{
		return false;
	}
	for (int i = 1; i < length; i++)
	{
		if (!(IsCharLower(id[i]) || IsCharNumeric(id[i]) || id[i] == '_' || id[i] == '-'))
		{
			return false;
		}
	}
	return true;
}

void LoadMenuDefinition(const char[] directory, const char[] id)
{
	char path[PLATFORM_MAX_PATH];
	FormatEx(path, sizeof(path), "%s/%s.txt", directory, id);
	KeyValues kv = new KeyValues("Menu");
	kv.SetEscapeSequences(true);
	char root[NAME_SIZE];
	if (!kv.ImportFromFile(path) || !kv.GetSectionName(root, sizeof(root)) || !StrEqual(root, "Menu", false))
	{
		LogError("Cannot read menu definition: %s", path);
		delete kv;
		return;
	}
	if (!kv.GetNum("enabled", 1))
	{
		delete kv;
		return;
	}
	if (!kv.JumpToKey("Commands"))
	{
		LogError("Missing Commands section in %s", path);
		delete kv;
		return;
	}
	kv.Rewind();
	g_Menus.SetValue(id, kv);

	// Read one extra byte so an overlong opening command cannot be registered truncated.
	char command[33];
	kv.GetString("command", command, sizeof(command));
	if (command[0] == '\0')
	{
		return;
	}
	bool valid = strlen(command) <= 31 && StrContains(command, "sm_") == 0 && command[3] != '\0';
	for (int i = 3; valid && command[i]; i++)
	{
		valid = IsCharLower(command[i]) || IsCharNumeric(command[i]) || command[i] == '_';
	}
	if (!valid || CommandExists(command) || FindConVar(command) != null)
	{
		LogError("Menu %s has an invalid or already registered opening command: %s", id, command);
		return;
	}
	g_Commands.SetString(command, id);
	RegConsoleCmd(command, OpenMenuCommand, "Opens a configured L4D2 panel menu");
}

KeyValues Definition(const char[] id)
{
	KeyValues kv;
	if (g_Menus.GetValue(id, kv))
	{
		kv.Rewind();
	}
	return kv;
}

bool Allowed(int client, KeyValues kv, const char[] field = "admin")
{
	char access[31];
	kv.GetString(field, access, sizeof(access));
	return access[0] == '\0' || (strlen(access) <= 29 && CheckCommandAccess(client, access, ADMFLAG_GENERIC));
}

bool AllowsItem(int client, KeyValues kv)
{
	if (!Allowed(client, kv))
	{
		return false;
	}
	char mode[12], access[31], linked[ID_SIZE];
	kv.GetString("menu", linked, sizeof(linked));
	if (linked[0])
	{
		KeyValues destination;
		if (!g_Menus.GetValue(linked, destination) || destination == kv)
		{
			return false;
		}
		destination.Rewind();
		return Allowed(client, destination);
	}
	kv.GetString("execute", mode, sizeof(mode), "player");
	kv.GetString("admin", access, sizeof(access));
	return StrEqual(mode, "player") || (StrEqual(mode, "server") && access[0] != '\0');
}

public Action OpenMenuCommand(int client, int args)
{
	if (client < 1 || !IsClientInGame(client) || IsFakeClient(client))
	{
		return Plugin_Handled;
	}
	char command[32], id[ID_SIZE];
	GetCmdArg(0, command, sizeof(command));
	for (int i = 0; command[i]; i++)
	{
		command[i] = CharToLower(command[i]);
	}
	if (!g_Commands.GetString(command, id, sizeof(id)))
	{
		return Plugin_Handled;
	}
	KeyValues kv = Definition(id);
	if (kv == null || !Allowed(client, kv))
	{
		ReplyToCommand(client, "You do not have access to this menu.");
		return Plugin_Handled;
	}
	g_Depth[client] = 0;
	strcopy(g_ID[client][0], ID_SIZE, id);
	g_Category[client][0][0] = '\0';
	EnterMenu(client);
	return Plugin_Handled;
}

KeyValues Current(int client)
{
	int depth = g_Depth[client];
	// Revalidate the whole navigation path in case access changed after opening it.
	for (int i = 0; i < depth; i++)
	{
		KeyValues parent = Definition(g_ID[client][i]);
		if (parent == null || !Allowed(client, parent) || !parent.JumpToKey("Commands")
			|| !parent.JumpToKey(g_Category[client][i]) || !Allowed(client, parent)
			|| !parent.JumpToKey(g_Link[client][i]) || !Allowed(client, parent))
		{
			return null;
		}
	}
	KeyValues kv = Definition(g_ID[client][depth]);
	if (kv == null || !Allowed(client, kv) || !kv.JumpToKey("Commands"))
	{
		return null;
	}
	if (g_Category[client][depth][0] && (!kv.JumpToKey(g_Category[client][depth]) || !Allowed(client, kv)))
	{
		return null;
	}
	return kv;
}

KeyValues CurrentItem(int client)
{
	KeyValues kv = Current(client);
	if (kv == null || !kv.JumpToKey(g_Item[client]) || !AllowsItem(client, kv))
	{
		return null;
	}
	return kv;
}

bool OnlySection(KeyValues kv, char[] name, int size)
{
	return kv.GotoFirstSubKey() && kv.GetSectionName(name, size) && !kv.GotoNextKey();
}

void EnterMenu(int client)
{
	int depth = g_Depth[client];
	KeyValues kv = Definition(g_ID[client][depth]);
	g_Open[client] = null;
	g_Step[client] = 0;
	if (kv == null)
	{
		return;
	}
	g_Direct[client] = kv.GetNum("direct") == 1;
	if (!g_Direct[client])
	{
		ShowPage(client);
		return;
	}
	kv = Current(client);
	char category[NAME_SIZE], entry[NAME_SIZE], picker[NAME_SIZE], link[ID_SIZE];
	if (kv != null && OnlySection(kv, category, sizeof(category)) && Allowed(client, kv)
		&& OnlySection(kv, entry, sizeof(entry)) && Allowed(client, kv))
	{
		kv.GetString("menu", link, sizeof(link));
		if (!link[0] && OnlySection(kv, picker, sizeof(picker)) && StrEqual(picker, "1"))
		{
			strcopy(g_Category[client][depth], NAME_SIZE, category);
			strcopy(g_Item[client], NAME_SIZE, entry);
			NextArgument(client);
			return;
		}
	}
	PrintToChat(client, "[Menu] This picker is unavailable or you do not have access.");
}

void ShowPage(int client)
{
	int depth = g_Depth[client];
	KeyValues kv = Definition(g_ID[client][depth]);
	char title[NAME_SIZE];
	if (kv != null)
	{
		kv.GetString("title", title, sizeof(title), g_ID[client][depth]);
	}
	kv = Current(client);
	if (kv == null)
	{
		return;
	}
	bool category = g_Category[client][depth][0] != '\0';
	Menu menu = new Menu(MenuHandler_Main);
	menu.SetTitle("%s", category ? g_Category[client][depth] : title);
	menu.ExitBackButton = category || depth > 0;
	if (kv.GotoFirstSubKey())
	{
		char name[NAME_SIZE];
		do
		{
			if (category ? AllowsItem(client, kv) : Allowed(client, kv))
			{
				kv.GetSectionName(name, sizeof(name));
				menu.AddItem(name, name);
			}
		}
		while (kv.GotoNextKey());
	}
	Display(client, menu);
}

void Display(int client, Menu menu)
{
	if (!menu.ItemCount)
	{
		menu.AddItem("", "No available options", ITEMDRAW_DISABLED);
	}
	g_Open[client] = menu;
	// SourceMod calls Cancel and End even when displaying the menu fails.
	menu.Display(client, 30);
}

bool HandleEvent(Menu menu, MenuAction action, int client)
{
	if (action == MenuAction_End)
	{
		delete menu;
		return false;
	}
	if (client < 1 || g_Open[client] != menu)
	{
		return false;
	}
	g_Open[client] = null;
	return IsClientInGame(client);
}

public void MenuHandler_Main(Menu menu, MenuAction action, int client, int item)
{
	if (!HandleEvent(menu, action, client))
	{
		return;
	}
	int depth = g_Depth[client];
	if (action == MenuAction_Cancel && item == MenuCancel_ExitBack)
	{
		if (g_Category[client][depth][0])
		{
			g_Category[client][depth][0] = '\0';
		}
		else if (depth > 0)
		{
			g_Depth[client]--;
		}
		ShowPage(client);
	}
	else if (action == MenuAction_Select)
	{
		char name[NAME_SIZE];
		if (!menu.GetItem(item, name, sizeof(name)))
		{
			return;
		}
		if (!g_Category[client][depth][0])
		{
			strcopy(g_Category[client][depth], NAME_SIZE, name);
			ShowPage(client);
			return;
		}
		strcopy(g_Item[client], NAME_SIZE, name);
		KeyValues kv = CurrentItem(client);
		if (kv == null)
		{
			return;
		}
		char other[ID_SIZE];
		kv.GetString("menu", other, sizeof(other));
		if (other[0])
		{
			for (int i = 0; i <= depth; i++)
			{
				if (StrEqual(g_ID[client][i], other))
				{
					PrintToChat(client, "[Menu] That menu is already open in this path.");
					ShowPage(client);
					return;
				}
			}
			if (++depth >= DEPTH)
			{
				PrintToChat(client, "[Menu] The submenu limit was reached.");
				ShowPage(client);
				return;
			}
			strcopy(g_Link[client][depth - 1], NAME_SIZE, name);
			g_Depth[client] = depth;
			strcopy(g_ID[client][depth], ID_SIZE, other);
			g_Category[client][depth][0] = '\0';
			EnterMenu(client);
			return;
		}
		g_Step[client] = 0;
		NextArgument(client);
	}
}

bool PlayerMatch(int target, KeyValues step)
{
	if (target < 1 || target > MaxClients || !IsClientInGame(target))
	{
		return false;
	}
	char value[16];
	step.GetString("state", value, sizeof(value), "any");
	if (!(StrEqual(value, "any") || (StrEqual(value, "alive") && IsPlayerAlive(target)) || (StrEqual(value, "dead") && !IsPlayerAlive(target))))
	{
		return false;
	}
	step.GetString("team", value, sizeof(value), "any");
	int team = GetClientTeam(target);
	return StrEqual(value, "any") || (StrEqual(value, "survivor") && team == 2) || (StrEqual(value, "infected") && team == 3) || (StrEqual(value, "spectator") && team == 1);
}

bool ValidValue(const char[] value)
{
	int length = strlen(value);
	if (length == 0 || length >= NAME_SIZE)
	{
		return false;
	}
	for (int i = 0; i < length; i++)
	{
		if (value[i] == ';' || value[i] == '"' || value[i] == '\\' || value[i] == '%' || (value[i] >= 0 && value[i] < 32))
		{
			return false;
		}
	}
	return true;
}

void NextArgument(int client)
{
	KeyValues kv = CurrentItem(client);
	if (kv == null)
	{
		return;
	}
	char key[4], mode[12];
	kv.GetString("execute", mode, sizeof(mode), "player");
	IntToString(g_Step[client] + 1, key, sizeof(key));
	if (!kv.JumpToKey(key))
	{
		RunAction(client);
		return;
	}
	if (g_Step[client] >= STEPS)
	{
		PrintToChat(client, "[Menu] Too many arguments.");
		return;
	}
	char type[16], title[NAME_SIZE];
	kv.GetString("type", type, sizeof(type), "list");
	kv.GetString("title", title, sizeof(title), "Select an option");
	Menu menu = new Menu(MenuHandler_Argument);
	menu.SetTitle("%s", title);
	menu.ExitBackButton = !g_Direct[client] || g_Depth[client] > 0;
	char info[NAME_SIZE + 1], label[NAME_SIZE], value[NAME_SIZE + 1];
	if (StrEqual(type, "player") || (StrEqual(type, "groupplayer") && !StrEqual(mode, "server")))
	{
		for (int i = 1; i <= MaxClients; i++)
		{
			if (PlayerMatch(i, kv))
			{
				GetClientName(i, label, sizeof(label));
				FormatEx(info, sizeof(info), "p%d", GetClientUserId(i));
				menu.AddItem(info, label);
			}
		}
	}
	if ((StrEqual(type, "group") || StrEqual(type, "groupplayer")) && !StrEqual(mode, "server"))
	{
		for (int i = 0; i < g_GroupNames.Length; i++)
		{
			g_GroupNames.GetString(i, label, sizeof(label));
			g_GroupValues.GetString(i, value, sizeof(value));
			FormatEx(info, sizeof(info), "v%s", value);
			menu.AddItem(info, label);
		}
	}
	else if (StrEqual(type, "mapcycle") && !StrEqual(mode, "server"))
	{
		char path[PLATFORM_MAX_PATH];
		kv.GetString("path", path, sizeof(path), "mapcycle.txt");
		if (path[0] != '/' && StrContains(path, "..") == -1 && StrContains(path, ":") == -1 && StrContains(path, "\\") == -1)
		{
			File list = OpenFile(path, "rt");
			if (list != null)
			{
				char map[PLATFORM_MAX_PATH];
				while (!list.EndOfFile() && list.ReadLine(map, sizeof(map)))
				{
					TrimString(map);
					if (ValidValue(map) && IsMapValid(map))
					{
						FormatEx(info, sizeof(info), "v%s", map);
						menu.AddItem(info, map);
					}
				}
				delete list;
			}
		}
	}
	else if (StrEqual(type, "onoff"))
	{
		menu.AddItem("v1", "On");
		menu.AddItem("v0", "Off");
	}
	else if (StrEqual(type, "list"))
	{
		char field[8];
		for (int i = 1; i <= 99; i++)
		{
			IntToString(i, key, sizeof(key));
			kv.GetString(key, value, sizeof(value));
			if (!value[0])
			{
				break;
			}
			FormatEx(field, sizeof(field), "%d*", i);
			if (ValidValue(value) && Allowed(client, kv, field))
			{
				FormatEx(field, sizeof(field), "%d.", i);
				kv.GetString(field, label, sizeof(label), value);
				FormatEx(info, sizeof(info), "o%d", i);
				menu.AddItem(info, label);
			}
		}
	}
	if (g_Direct[client] && StrEqual(type, "player") && menu.ItemCount == 0)
	{
		menu.AddItem("", "No matching players", ITEMDRAW_DISABLED);
	}
	Display(client, menu);
}

public void MenuHandler_Argument(Menu menu, MenuAction action, int client, int item)
{
	if (!HandleEvent(menu, action, client))
	{
		return;
	}
	if (action == MenuAction_Cancel && item == MenuCancel_ExitBack)
	{
		g_Step[client] = 0;
		if (g_Direct[client])
		{
			g_Direct[client] = false;
			g_Depth[client]--;
		}
		ShowPage(client);
		return;
	}
	char info[NAME_SIZE + 1];
	if (action != MenuAction_Select || !menu.GetItem(item, info, sizeof(info)))
	{
		return;
	}
	int step = g_Step[client]++;
	g_Targets[client][step] = info[0] == 'p' ? StringToInt(info[1]) : 0;
	g_Options[client][step] = info[0] == 'o' ? StringToInt(info[1]) : 0;
	g_Values[client][step][0] = '\0';
	if (info[0] == 'v')
	{
		strcopy(g_Values[client][step], NAME_SIZE, info[1]);
	}
	NextArgument(client);
}

bool CollectArguments(int client, KeyValues kv)
{
	char key[8], method[16];
	for (int i = 0; i < g_Step[client]; i++)
	{
		IntToString(i + 1, key, sizeof(key));
		if (!kv.JumpToKey(key))
		{
			return false;
		}
		if (g_Targets[client][i])
		{
			int target = GetClientOfUserId(g_Targets[client][i]);
			if (!PlayerMatch(target, kv))
			{
				return false;
			}
			kv.GetString("method", method, sizeof(method), "userid");
			if (StrEqual(method, "userid"))
			{
				FormatEx(g_Values[client][i], NAME_SIZE, "#%d", g_Targets[client][i]);
			}
			else if (StrEqual(method, "userid2") || StrEqual(method, "clientid"))
			{
				IntToString(StrEqual(method, "clientid") ? target : g_Targets[client][i], g_Values[client][i], NAME_SIZE);
			}
			else if (StrEqual(method, "steamid"))
			{
				if (!GetClientAuthId(target, AuthId_Steam2, g_Values[client][i], NAME_SIZE)) return false;
			}
			else if (StrEqual(method, "ip"))
			{
				if (!GetClientIP(target, g_Values[client][i], NAME_SIZE)) return false;
			}
			else
			{
				return false;
			}
		}
		else if (g_Options[client][i])
		{
			int option = g_Options[client][i];
			FormatEx(key, sizeof(key), "%d*", option);
			if (!Allowed(client, kv, key)) return false;
			IntToString(option, key, sizeof(key));
			kv.GetString(key, g_Values[client][i], NAME_SIZE);
		}
		if (!ValidValue(g_Values[client][i])) return false;
		kv.GoBack();
	}
	return true;
}

// Interpolate the original template once. Values can never introduce new substitutions.
bool Expand(int client, const char[] command, char[] output, int limit)
{
	bool quoted, used[STEPS];
	int pos;
	for (int i = 0; command[i]; i++)
	{
		char c = command[i];
		if (c == ';' || c == '\\' || c == '%' || (c >= 0 && c < 32)) return false;
		if (!quoted && i > 0 && command[i-1] == ' ' && (c == '#' || c == '@') && IsCharNumeric(command[i+1]))
		{
			int index = command[i+1] - '1';
			if (index < 0 || index >= g_Step[client] || (command[i+2] != '\0' && command[i+2] != ' ')) return false;
			int length = strlen(g_Values[client][index]);
			if (pos + length + (c == '#' ? 2 : 0) >= limit) return false;
			if (c == '#') output[pos++] = '"';
			for (int j = 0; j < length; j++) output[pos++] = g_Values[client][index][j];
			if (c == '#') output[pos++] = '"';
			used[index] = true;
			i++;
		}
		else
		{
			if (pos >= limit - 1) return false;
			if (c == '"') quoted = !quoted;
			output[pos++] = c;
		}
	}
	for (int i = 0; i < g_Step[client]; i++) if (!used[i]) return false;
	output[pos] = '\0';
	return !quoted && pos > 0;
}

void RunAction(int client)
{
	KeyValues kv = CurrentItem(client);
	char command[CMD_SIZE + 1], result[CMD_SIZE], mode[12];
	if (kv == null || !CollectArguments(client, kv))
	{
		PrintToChat(client, "[Menu] That option or player is no longer available.");
		if (g_Direct[client])
		{
			g_Step[client] = 0;
			NextArgument(client);
		}
		else
		{
			ShowPage(client);
		}
		return;
	}
	kv.GetString("cmd", command, sizeof(command));
	kv.GetString("execute", mode, sizeof(mode), "player");
	if (strlen(command) >= CMD_SIZE || !Expand(client, command, result, sizeof(result)))
	{
		PrintToChat(client, "[Menu] Invalid command template.");
		return;
	}
	g_Step[client] = 0;
	if (StrEqual(mode, "server"))
	{
		ServerCommand("%s", result);
	}
	else
	{
		FakeClientCommand(client, "%s", result);
	}
}

public void OnPluginEnd()
{
	if (g_Menus != null)
	{
		StringMapSnapshot keys = g_Menus.Snapshot();
		char id[ID_SIZE];
		for (int i = 0; i < keys.Length; i++)
		{
			keys.GetKey(i, id, sizeof(id));
			KeyValues kv = Definition(id);
			delete kv;
		}
		delete keys;
	}
}

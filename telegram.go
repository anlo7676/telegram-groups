package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Params = map[string]any
type Client struct {
	url  string
	http *http.Client
}
type Failure struct{ Code, Retry int }

func (f Failure) Error() string { return fmt.Sprintf("Telegram %d", f.Code) }
func (c Client) call(ctx context.Context, method string, data Params, out any) error {
	timeout := 5 * time.Second
	if method == "getUpdates" {
		timeout = 40 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if data == nil {
		data = Params{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.url+method, bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid bot url")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return Failure{Code: 503}
	}
	defer resp.Body.Close()
	var res struct {
		OK         bool
		Result     json.RawMessage
		Code       int `json:"error_code"`
		Parameters struct {
			Retry int `json:"retry_after"`
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&res) != nil {
		return Failure{Code: 503}
	}
	if !res.OK || resp.StatusCode != http.StatusOK {
		// A gateway failure must not turn into a safe-to-retry 429 from the body.
		code := resp.StatusCode
		if code == http.StatusOK {
			code = res.Code
		}
		if code < 400 || code > 599 {
			code = http.StatusServiceUnavailable
		}
		return Failure{code, res.Parameters.Retry}
	}
	// Mutations without an output object return true. In particular, null
	// is neither acknowledgement of a mutation nor a successful empty poll.
	if len(res.Result) == 0 || string(res.Result) == "null" ||
		out == nil && string(res.Result) != "true" ||
		out != nil && json.Unmarshal(res.Result, out) != nil {
		return Failure{Code: 503}
	}
	return nil
}

type User struct {
	ID       int64
	Username string
	Bot      bool   `json:"is_bot"`
	Name     string `json:"first_name"`
}
type Chat struct {
	ID          int64
	Type, Title string
}
type Entity struct{ Type, URL string }
type Message struct {
	NewMembers                                               []User   `json:"new_chat_members"`
	Gone                                                     *User    `json:"left_chat_member"`
	Pinned                                                   *Message `json:"pinned_message"`
	Caption                                                  string
	Entities                                                 []Entity
	CaptionEntities                                          []Entity        `json:"caption_entities"`
	Forward                                                  json.RawMessage `json:"forward_origin"`
	Photo, Video, Document, Audio, Sticker, Animation, Voice json.RawMessage
	EditDate                                                 int64 `json:"edit_date"`
	ID                                                       int64 `json:"message_id"`
	Text                                                     string
	From                                                     User
	Chat                                                     Chat
	Date                                                     int64
	Sender                                                   *Chat    `json:"sender_chat"`
	Reply                                                    *Message `json:"reply_to_message"`
	Topic                                                    int64    `json:"message_thread_id"`
	To                                                       int64    `json:"migrate_to_chat_id"`
	Old                                                      int64    `json:"migrate_from_chat_id"`
}
type Member struct {
	Invite   bool `json:"can_invite_users"`
	Pin      bool `json:"can_pin_messages"`
	User     User
	Status   string
	Present  bool  `json:"is_member"`
	Until    int64 `json:"until_date"`
	Delete   bool  `json:"can_delete_messages"`
	Restrict bool  `json:"can_restrict_members"`
	CanSend  bool  `json:"can_send_messages"`
	Other    bool
}

func (m Member) inside() bool {
	return m.Status == "member" || m.admin() || (m.Status == "restricted" && m.Present)
}
func (m Member) admin() bool { return m.Status == "administrator" || m.Status == "creator" }
func (m Member) can(del, basic bool) bool {
	if m.Status == "creator" {
		return true
	}
	return m.admin() && ((del && (m.Delete || basic)) || (!del && m.Restrict))
}
func (c Client) member(ctx context.Context, chat, uid int64) (Member, error) {
	var raw json.RawMessage
	var m Member
	if e := c.call(ctx, "getChatMember", Params{"chat_id": chat, "user_id": uid}, &raw); e != nil {
		return m, e
	}
	var flags map[string]any
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(raw, &flags) != nil || m.Status == "" || m.User.ID != uid {
		return m, Failure{Code: 503}
	}
	for k, v := range flags {
		if strings.HasPrefix(k, "can_") && v == true {
			m.Other = true
		}
	}
	return m, nil
}

type Change struct {
	Invite *struct {
		Name string
		Link string `json:"invite_link"`
	} `json:"invite_link"`
	Chat Chat
	From User
	Date int64
	Old  Member `json:"old_chat_member"`
	New  Member `json:"new_chat_member"`
}
type JoinRequest struct {
	Chat    Chat
	From    User
	Contact int64 `json:"user_chat_id"`
	Date    int64
}
type Callback struct {
	ID, Data string
	From     User
	Message  *Message
}
type Update struct {
	Callback *Callback    `json:"callback_query"`
	Request  *JoinRequest `json:"chat_join_request"`
	Edited   *Message     `json:"edited_message"`
	ID       int64        `json:"update_id"`
	Message  *Message
	Me       *Change `json:"my_chat_member"`
	Change   *Change `json:"chat_member"`
}

// Event deliberately omits ordinary chat text and reply bodies.
type Event struct {
	Handle                                         string `json:",omitempty"`
	Source                                         string `json:",omitempty"`
	Op                                             string `json:",omitempty"`
	ReplyKey                                       string `json:",omitempty"`
	Chat, UID, Actor, Seq, Date, Msg, Topic, Other int64
	Kind, Arg, Name, SID, Phase                    string
	IntendedUntil, PreviousOwned, FirstWait        int64 `json:",omitempty"`
	ExternalMute, DirectUnmute                     bool  `json:",omitempty"`
	ReplyDate, Generation                          int64
}

func normalize(u Update, bot User) (Chat, string, Event) {
	e := Event{Seq: u.ID}
	if b := u.Callback; b != nil {
		return Chat{}, "", callbackEvent(b, u.ID)
	}
	if a := u.Request; a != nil {
		if a.Chat.ID < 0 && a.From.ID > 0 && !a.From.Bot && a.Contact > 0 {
			e.Kind = "application"
			e.Chat = a.Chat.ID
			e.UID = a.From.ID
			e.Actor = a.Contact
			e.Date = a.Date
		}
		return a.Chat, "", e
	}
	if c := u.Me; c != nil {
		return c.Chat, c.New.Status, e
	}
	if c := u.Change; c != nil {
		e.Chat = c.Chat.ID
		e.UID = c.New.User.ID
		e.Name = c.New.User.Name
		e.Handle = c.New.User.Username
		e.Actor = c.From.ID
		e.Date = c.Date
		switch {
		case c.New.User.Bot:
		case !c.Old.inside() && c.New.inside() && !c.New.admin():
			e.Kind = "join"
			if c.Invite != nil {
				e.Source = c.Invite.Name
				if e.Source == "" {
					e.Source = digest(c.Invite.Link)[:12]
				}
			}
			e.Arg = c.New.Status
		case c.Old.inside() && !c.New.inside():
			e.Kind = "leave"
		case c.From.ID != bot.ID && (c.New.Status == "restricted" || c.Old.Status == "restricted" || c.New.admin()):
			e.Kind = "external"
			e.ExternalMute = c.New.muted() && c.From.ID > 0 && c.From.ID != e.UID
			if e.ExternalMute {
				e.IntendedUntil = c.New.Until
			}
			e.Arg = c.New.Status
		}
		return c.Chat, "", e
	}
	m := u.Message
	if m == nil {
		return Chat{}, "", e
	}
	e.Chat = m.Chat.ID
	e.Actor = m.From.ID
	e.Date = m.Date
	e.Topic = m.Topic
	if m.To < 0 || m.Old < 0 {
		e.Kind = "migrate"
		e.Other = m.To
		if m.Old < 0 {
			e.Chat = m.Old
			e.Other = m.Chat.ID
		}
		return m.Chat, "", e
	}
	words := strings.Fields(m.Text)
	if m.Sender != nil || m.From.Bot || m.From.ID <= 0 || len(words) == 0 {
		return m.Chat, "", e
	}
	cmd, to, mentioned := strings.Cut(words[0], "@")
	if mentioned && !strings.EqualFold(bot.Username, to) {
		return m.Chat, "", e
	}
	r := m.Reply
	if m.Chat.Type == "private" && m.Chat.ID == m.From.ID {
		e.UID = e.Actor
		switch {
		case cmd == "/appeal" && len(words) >= 3:
			id, err := strconv.ParseInt(words[1], 10, 64)
			if err == nil && id < 0 {
				e.Chat = id
				e.Kind = "appeal"
				e.Arg = strings.Join(words[2:], " ")
			}
		case cmd == "/unmute" && len(words) == 1:
			e.Kind = "choose_unmute"
		case cmd == "/start" && len(words) == 2 && strings.HasPrefix(words[1], "u_") && len(words[1]) == 34:
			e.Kind = "choose_unmute"
			e.SID = words[1]
		case cmd == "/verify":
			e.Kind = "select"
		case cmd == "/start" && len(words) == 2 && strings.HasPrefix(words[1], "verify_") && len(words[1]) <= 64:
			e.Kind = "select"
			e.SID = strings.TrimPrefix(words[1], "verify_")
		case cmd == "/help" || cmd == "/start":
			e.Kind = "help"
		case r != nil && r.From.ID == bot.ID && r.ID > 0 && !strings.HasPrefix(cmd, "/"):
			e.Kind = "answer"
			e.Msg = r.ID
			if n, err := strconv.Atoi(strings.TrimSpace(m.Text)); len(m.Text) <= 12 && err == nil {
				e.Arg = strconv.Itoa(n)
			}
		}
	} else if m.Chat.Type == "supergroup" || m.Chat.Type == "group" {
		switch cmd {
		case "/start":
			if mentioned {
				e.Kind = "help"
			}
		case "/help", "/verify":
			e.Kind = "help"
		case "/report":
			if r != nil && r.From.ID > 0 && r.From.ID != m.From.ID && r.Sender == nil && !r.From.Bot && r.ID > 0 {
				e.Kind = "report"
				e.UID = r.From.ID
				e.Msg = r.ID
			}
		case "/ban", "/kick", "/unban", "/warn", "/unwarn", "/resetwarn", "/warns", "/delban", "/delmute", "/info", "/id", "/pin", "/unpin", "/purge", "/lock", "/unlock", "/night", "/rules":
			e.Kind = "mod"
			e.Op = cmd[1:]
			e.UID = e.Actor
			e.Msg = m.ID
			if r != nil && r.From.ID > 0 && r.Sender == nil && !r.From.Bot {
				e.Msg = r.ID
				e.UID = r.From.ID
				e.ReplyDate = r.Date
			}
			if len(words) > 1 {
				if len(words) != 2 || len(words[1]) > 9 || duration(words[1], 0, 365*1440) == 0 {
					e.Kind = ""
					e.Op = ""
					return m.Chat, "", e
				}
				e.Arg = words[1]
			}
		case "/mute", "/unmute", "/del":
			if r == nil || r.Sender != nil || r.From.ID <= 0 || r.From.Bot && !(cmd == "/unmute" && r.From.ID == bot.ID) {
				e.Kind = "usage"
				e.Arg = cmd
				break
			}
			e.Kind = cmd[1:]
			e.DirectUnmute = cmd == "/unmute" && !r.From.Bot && r.ID > 0
			e.Msg = r.ID
			e.ReplyDate = r.Date
			e.UID = r.From.ID
			if len(words) > 1 {
				e.Arg = "invalid"
				if len(words) == 2 && len(words[1]) <= 12 && strings.Trim(words[1], "0123456789mhd") == "" {
					e.Arg = words[1]
				}
			}
		}
	}
	return m.Chat, "", e
}
func duration(s string, def, limit int) int64 {
	if s == "" {
		return int64(def) * 60
	}
	if len(s) < 2 || len(s) > 9 {
		return 0
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n < 1 {
		return 0
	}
	n *= map[byte]int{'d': 1440, 'h': 60, 'm': 1}[s[len(s)-1]]
	if n > limit {
		return 0
	}
	return int64(n) * 60
}

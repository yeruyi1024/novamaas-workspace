package service

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// Only desktop fields belong here. In particular, never embed the dashboard user.
type AgentUser struct {
	UserID      string  `json:"userId,omitempty"`
	YID         string  `json:"yid"`
	Nickname    string  `json:"nickname"`
	AvatarURL   *string `json:"avatarUrl"`
	AccountMode string  `json:"accountMode"`
}

type AgentProfile struct {
	AgentUser
	ID     int `json:"id"`
	Status int `json:"status"`
}

type AgentSummary struct {
	ID                    int               `json:"id"`
	Nickname              string            `json:"nickname"`
	AvatarURL             *string           `json:"avatarUrl"`
	TotalCreditsRemaining float64           `json:"totalCreditsRemaining"`
	CreditItems           []AgentCreditItem `json:"creditItems"`
}

// B1 can embed this snapshot alongside its tokens. C3 uses Summary internally.
type AgentAccountSnapshot struct {
	User    AgentUser      `json:"user"`
	Quota   AgentQuotaView `json:"quota"`
	Summary AgentSummary   `json:"-"`
}

func agentUser(user *model.User) AgentUser {
	name := strings.TrimSpace(user.DisplayName)
	if name == "" {
		name = user.Username
	}
	return AgentUser{YID: strconv.Itoa(user.Id), Nickname: name, AccountMode: "personal"}
}

func GetAgentProfile(userID int) (AgentProfile, error) {
	user, err := model.GetUserById(userID, false)
	if err != nil {
		return AgentProfile{}, err
	}
	return AgentProfile{AgentUser: agentUser(user), ID: user.Id, Status: user.Status}, nil
}

func GetAgentAccountSnapshot(userID int) (AgentAccountSnapshot, error) {
	user, err := model.GetUserById(userID, false)
	if err != nil {
		return AgentAccountSnapshot{}, err
	}
	token, err := model.GetAgentToken(userID)
	if err != nil {
		return AgentAccountSnapshot{}, err
	}
	return BuildAgentAccountSnapshot(user, token)
}

// BuildAgentAccountSnapshot also serves B1 with the user it just verified.
// Do not read a second user row between checking the auth version and issuing a session.
func BuildAgentAccountSnapshot(user *model.User, token *model.Token) (AgentAccountSnapshot, error) {
	quota, err := AgentQuota(user, token)
	if err != nil {
		return AgentAccountSnapshot{}, err
	}
	account := agentUser(user)
	account.UserID = account.YID
	return AgentAccountSnapshot{
		User:  account,
		Quota: quota,
		Summary: AgentSummary{
			ID: user.Id, Nickname: account.Nickname, AvatarURL: account.AvatarURL,
			TotalCreditsRemaining: quota.CreditsRemaining, CreditItems: quota.CreditItems,
		},
	}, nil
}

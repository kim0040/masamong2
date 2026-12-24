package application

import (
	"errors"

	"masamong/internal/action"
	"masamong/internal/errclass"
	"masamong/internal/errcode"
	"masamong/internal/providers"
	"masamong/internal/providers/openai"
)

// chatFail is the failed test answer of the console (the Lab, the last step of the first setup) and of
// `masamong chat`. It names what to do next: the one who reads it has just saved a key and does not know
// where a log is.
func (s *Service) chatFail(req action.Request, err error) action.Result {
	m, _ := modelOf(s.Doc(), "response")
	code, key, retry := chatFailure(err)
	s.Log.Warn("action failed", "action", req.Action, "code", code, "key", key, "err", err)
	res := s.refuse(req, code, key, "provider", providerName(req.Locale, m.Provider), "model", m.Model)
	res.Error.Retryable = retry
	return res
}

// chatFailure names the reason an answer failed: the error code, the sentence, and whether the same
// question can work a moment later.
func chatFailure(err error) (code, key string, retry bool) {
	switch {
	case errors.Is(err, ErrChatDisabled):
		return errcode.FeatureDisabled, "chat.fail.off", false
	case errors.Is(err, ErrChatBudget):
		return errcode.BudgetExceeded, "chat.fail.budget", false
	case errors.Is(err, ErrChatBusy):
		return errcode.ToolLimited, "chat.fail.wait", true
	case errors.Is(err, ErrChatLimited):
		return errcode.ToolLimited, "chat.fail.limit", false
	case errors.Is(err, errQuota): // the daily limit that is set here: buying credit does not help
		return errcode.ToolLimited, "chat.fail.daily", false
	case errors.Is(err, openai.ErrOwnKey):
		return errcode.ProviderRejected, "chat.fail.own_key", false
	case errors.Is(err, errNoChatModel):
		return errcode.ProviderUnconfigured, "chat.fail.no_model", false
	case errors.Is(err, providers.ErrNoCredential):
		return errcode.ProviderUnconfigured, "chat.fail.no_key", false
	}
	switch errclass.Of(err) {
	case errclass.Quota:
		return errcode.ProviderRejected, "chat.fail.credit", false
	case errclass.Auth, errclass.Permission:
		return errcode.ProviderRejected, "chat.fail.key", false
	case errclass.NotFound, errclass.Unsupported:
		return errcode.ProviderRejected, "chat.fail.model", false
	case errclass.RateLimited:
		return errcode.ProviderRateLimited, "chat.fail.wait", true
	case errclass.Overloaded, errclass.Timeout:
		return errcode.ProviderUnavailable, "chat.fail.wait", true
	case errclass.Empty: // also what a content filter stopped
		return errcode.ProviderUnavailable, "chat.fail.empty", true
	case errclass.Network:
		return errcode.ProviderUnavailable, "chat.fail.network", true
	}
	return errcode.InvalidInput, "chat.fail.other", false
}

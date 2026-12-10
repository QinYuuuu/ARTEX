package dto

type AuthStatus struct {
	Initialized bool `json:"initialized"`
}
type AuthToken struct {
	Token string `json:"token"`
}
type AuthLogin struct {
	Username string
	Password string
}
type AuthPasswordChange struct {
	OldPassword string
	NewPassword string
}

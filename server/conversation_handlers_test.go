package server

import (
	"github.com/Autumn-27/artex/api/handler/conversation"
	"github.com/Autumn-27/artex/common/dto"
	"net/http"
)

const maxConversationTitleRunes = 200
const maxConversationRequestBytes = 64 << 10

type conversationListItem = dto.ConversationListItem
type conversationDeleteItem = dto.ConversationDeleteItem

func (s *Server) conversationHandlerForTest() *conversation.Handler {
	cfg, err := s.httpConfig()
	if err != nil {
		panic(err)
	}
	h, err := conversation.New(cfg)
	if err != nil {
		panic(err)
	}
	return h
}
func (s *Server) pgListConversations(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().List(w, r)
}
func (s *Server) pgCreateConversation(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Create(w, r)
}
func (s *Server) pgDeleteConversationsBatch(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().DeleteBatch(w, r)
}
func (s *Server) pgRenameConversation(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Rename(w, r)
}
func (s *Server) pgUpdateConversation(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().UpdateProfile(w, r)
}
func (s *Server) pgDeleteConversation(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Delete(w, r)
}
func (s *Server) pgConversationMessages(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Messages(w, r)
}
func (s *Server) pgSendConversationMessage(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Send(w, r)
}
func (s *Server) pgStopConversation(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Stop(w, r)
}
func (s *Server) pgConversationMsgDetail(w http.ResponseWriter, r *http.Request) {
	s.conversationHandlerForTest().Detail(w, r)
}

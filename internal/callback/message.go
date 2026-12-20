package callback

type Message struct {
	AuthorizerAppid, MsgType, Event, EventKey, FromUserName, ToUserName, Content string
	Raw                                                                          []byte
}

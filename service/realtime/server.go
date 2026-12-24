package realtime

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/bpcoder16/pixiu/infra/websocketx"
)

const (
	serverCreated uint32 = iota // 新建服务的零值，Run 前拒绝握手。
	serverRunning               // Run 已启动，允许新连接进入握手流程。
	serverStopped               // Stop 或 Cancel 后停止接纳，后续 Run 也无法重新开启接纳。
)

// Server 组合业务 Session 和原始传输；HTTP 与本服务的生命周期均需由调用方管理。
// 构造后不得复制，Run 只执行一次，Stop/Wait/Cancel 可并发调用。
type Server struct {
	// 服务配置与业务回调。
	config Config
	// 注册完成后的消息分发入口。
	dispatch Handler
	// 底层 WebSocket 传输端点。
	endpoint *websocketx.Endpoint
	// 当前生命周期状态，控制是否接纳新连接。
	state atomic.Uint32
	// 标记 Run 是否已调用，防止重复启动。
	started atomic.Bool
	// 将传输连接关联到已初始化的业务会话，供消息和业务收尾回调使用。
	sessions sync.Map
	// 索引会话及 topic 订阅，供广播及按用户、设备、topic 推送时定位目标。
	targets pushIndex
	// 串行化推送登记和订阅变更，排空前须等已通过就绪检查的登记完成。
	pushMu sync.Mutex
	// 跟踪已接纳的推送，Stop 等待投递结束后再排空传输队列。
	pushes sync.WaitGroup
	// Stop 和 Cancel 共用一次异步排空。
	stopOnce sync.Once
	// 标记强制取消，使进行中的推送停止后续投递。
	canceled atomic.Bool
	// 已接纳的推送与底层传输收尾完成后关闭，供 Wait 和 Done 等待。
	done chan struct{}
}

// NewServer 只构造对象，不启动后台任务、不监听端口。
func NewServer(cfg Config) (*Server, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.Transport.ReadLimit == 0 {
		cfg.Transport.ReadLimit = 64 << 10
	}
	if cfg.Transport.MaxSendBytes == 0 {
		cfg.Transport.MaxSendBytes = 64 << 10
	}
	if cfg.MaxTopicsPerSession == 0 {
		cfg.MaxTopicsPerSession = 500
	}
	var routes Router
	if err := cfg.RegisterHandlers(&routes); err != nil {
		return nil, fmt.Errorf("realtime: register handlers: %w", err)
	}
	s := &Server{
		config:   cfg,
		done:     make(chan struct{}),
		dispatch: routes.seal(cfg.OnNotFound),
	}
	transport := cfg.Transport
	transport.Subprotocols = []string{SubprotocolJSON, SubprotocolProtobuf}
	transport.RequireSubprotocol = true
	transport.CheckReady = s.Ready
	transport.Authenticate = func(ctx context.Context, r *http.Request, clientIP string) (websocketx.Identity, error) {
		info, err := cfg.Authenticate(ctx, r, clientIP)
		info.clientIP = clientIP
		return websocketx.Identity{
			Subject: info.UserID,
			Value:   info,
		}, err
	}
	transport.OnOpen = s.onOpen
	transport.OnMessage = s.onMessage
	if cfg.OnClose != nil {
		transport.OnClose = s.onClose
	}
	transport.OnDetach = func(raw *websocketx.Session) {
		if v, ok := s.sessions.Load(raw); ok {
			s.targets.remove(v.(*Session))
		}
		if cfg.OnClose == nil {
			s.sessions.Delete(raw)
		}
	}
	if cfg.Revalidate != nil {
		transport.Revalidate = func(ctx context.Context, raw *websocketx.Session) error {
			// 复核可能先于 OnOpen 执行，直接读取握手身份。
			return cfg.Revalidate(ctx, raw.Identity().Value.(ClientInfo))
		}
	}
	endpoint, err := websocketx.New(transport)
	if err != nil {
		return nil, err
	}
	s.endpoint = endpoint
	return s, nil
}

// ServeHTTP 处理 WebSocket 握手。调用方和前置中间件不得改写 r.RemoteAddr，
// 底层 Endpoint 依赖 HTTP Server 提供的直连地址判断代理是否可信。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.endpoint.ServeHTTP(w, r)
}

// Run 进入就绪状态并等待真实收尾；Stop 先于 Run 时直接等待关闭，不重新接纳。
func (s *Server) Run() error {
	if !s.started.CompareAndSwap(false, true) {
		return ErrStarted
	}
	s.state.CompareAndSwap(serverCreated, serverRunning)
	return s.Wait(context.Background())
}

func (s *Server) Ready() bool { return s.state.Load() == serverRunning }

// Stop 启动有序排空，不提前取消已接纳的业务。
func (s *Server) Stop() error {
	s.pushMu.Lock()
	s.state.Store(serverStopped)
	s.pushMu.Unlock()
	_ = s.endpoint.StopInput()
	s.startDrain()
	return nil
}

func (s *Server) startDrain() {
	s.stopOnce.Do(func() {
		go func() {
			// Cancel 不等 pushMu。须先等已通过 Ready 检查的推送执行完 Add，再开始 Wait。
			s.pushMu.Lock()
			s.pushMu.Unlock()
			// 已接纳的投递先完成入队，然后传输层排空发送队列。
			s.pushes.Wait()
			_ = s.endpoint.Stop()
			<-s.endpoint.Done()
			close(s.done)
		}()
	})
}

// Wait 只等待收尾，期限到达时由调用方显式 Cancel。
func (s *Server) Wait(ctx context.Context) error {
	if ctx == nil {
		return websocketx.ErrNilContext
	}
	select {
	case <-s.done:
	default:
		select {
		case <-s.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.endpoint.Wait(ctx)
}

// Cancel 停止接纳并通知强制取消，不等待并发 Stop 或推送登记。忽略取消的业务仍会延迟 Done。
func (s *Server) Cancel() {
	s.state.Store(serverStopped)
	s.canceled.Store(true)
	s.endpoint.Cancel()
	s.startDrain()
}

func (s *Server) Done() <-chan struct{} { return s.done }

func (s *Server) onOpen(ctx context.Context, raw *websocketx.Session) error {
	session := &Session{
		raw:          raw,
		info:         raw.Identity().Value.(ClientInfo),
		maxSendBytes: s.config.Transport.MaxSendBytes,
	}
	if s.config.NewState != nil {
		session.state = s.config.NewState(session.info)
	}
	s.sessions.Store(raw, session)
	if s.config.OnClose == nil {
		// OnDetach 可能已在 NewState 期间执行；补删迟到的登记。
		select {
		case <-raw.Detached():
			s.sessions.Delete(raw)
		default:
		}
	}
	if s.config.OnOpen != nil {
		if err := s.config.OnOpen(ctx, session); err != nil {
			return err
		}
	}
	s.targets.add(ctx, session)
	return nil
}

func (s *Server) onMessage(ctx context.Context, raw *websocketx.Session, frame websocketx.Message) error {
	value, ok := s.sessions.Load(raw)
	if !ok {
		return websocketx.ErrClosed
	}
	session := value.(*Session)
	want := websocketx.Text
	if session.Subprotocol() == SubprotocolProtobuf {
		want = websocketx.Binary
	}
	if frame.Type != want {
		_, _ = raw.Close(1003, "unexpected message type")
		return ErrInvalidMessage
	}
	message, err := decodeEnvelope(session.Subprotocol(), frame.Data)
	if err != nil {
		_, _ = raw.Close(1007, "invalid envelope")
		return err
	}
	message.session = session
	message.ctx = ctx
	return s.dispatch(ctx, session, message)
}

func (s *Server) onClose(ctx context.Context, raw *websocketx.Session) {
	value, ok := s.sessions.LoadAndDelete(raw)
	if ok {
		s.config.OnClose(ctx, value.(*Session))
	}
}

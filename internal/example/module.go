package example

import (
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/httpclient"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/transaction"
)

type Deps struct {
	DB         *gorm.DB
	Redis      *redis.Client
	Minio      *minio.Client
	Bucket     string
	Namespace  string
	Publisher  *messaging.Publisher
	Settlement *httpclient.Client
}

type Module struct {
	svc *Service
}

func New(d Deps) *Module {
	var gateway *Gateway
	if d.Settlement != nil {
		gateway = NewGateway(d.Settlement)
	}

	return &Module{svc: NewService(
		NewRepository(d.DB),
		transaction.NewTx(d.DB),
		NewCache(d.Redis, d.Namespace),
		d.Publisher,
		gateway,
		NewStorage(d.Minio, d.Bucket),
	)}
}

func (m *Module) Registrars() []router.Registrar {
	return []router.Registrar{
		NewResourceHandler(m.svc),
		NewRequestHandler(m.svc),
	}
}

func (m *Module) MessageHandlers() map[string]messaging.Handler {
	events := NewEventHandler(m.svc)

	return map[string]messaging.Handler{
		RoutingRequestCreated:   events.RequestCreated,
		RoutingRequestCancelled: events.RequestCancelled,
	}
}

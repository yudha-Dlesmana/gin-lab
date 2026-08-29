package messaging

import (
	"fmt"

	"gin-boilerplate/internal/config"

	amqp "github.com/rabbitmq/amqp091-go"
)

const DeadLetterSuffix = ".dlq"

func DeadLetterName(c config.RabbitConfig) (exchange, queue string) {
	return c.Exchange + DeadLetterSuffix, c.Queue + DeadLetterSuffix
}

func Topology(c config.RabbitConfig) func(*amqp.Channel) error {
	deadExchange, deadQueue := DeadLetterName(c)
	return func(ch *amqp.Channel) error {
		if err := ch.ExchangeDeclare(deadExchange, amqp.ExchangeFanout, true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare exchange %s: %w", deadExchange, err)
		}
		if _, err := ch.QueueDeclare(deadQueue, true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare queue %s: %w", deadQueue, err)
		}
		if err := ch.QueueBind(deadQueue, "", deadExchange, false, nil); err != nil {
			return fmt.Errorf("bind queue %s: %w", deadQueue, err)
		}

		if err := ch.ExchangeDeclare(c.Exchange, amqp.ExchangeTopic, true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare exchange %s: %w", c.Exchange, err)
		}
		if _, err := ch.QueueDeclare(c.Queue, true, false, false, false, amqp.Table{
			"x-dead-letter-exchange": deadExchange,
		}); err != nil {
			return fmt.Errorf("declare queue %s: %w", c.Queue, err)
		}
		if err := ch.QueueBind(c.Queue, "#", c.Exchange, false, nil); err != nil {
			return fmt.Errorf("bind queue %s: %w", c.Queue, err)
		}

		return nil
	}
}

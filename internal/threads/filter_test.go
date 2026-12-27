package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsTragedyBlocksDeathPosts(t *testing.T) {
	blocked := []string{
		"Умерла Татьяна Тарасова.",
		"Некролог: прощание с актёром пройдёт в субботу.",
		"Подросток покончил с собой, это самоубийство в школе.",
		"В ДТП погибли три человека.",
		"Самолёт разбился при посадке.",
		"Суд признал убийство доказанным, обвиняемого казнили.",
		"Блогер написала, что желает смерти Роулинг.",
		"Лерчек с раком последней стадии.",
		"Врачи говорят о терминальной стадии.",
		"Теракт в центре города, есть жертвы.",
		"Человек утонул в реке.",
		"После давки на концерте объявили траур.",
	}
	for _, text := range blocked {
		assert.True(t, IsTragedy(text), text)
	}
}

func TestIsTragedyAllowsNonFatalIncidentsAndCharity(t *testing.T) {
	allowed := []string{
		"Акробат упал на льду на «Щелкунчике» и попал в больницу.",
		"Машина провалилась под землю в Казани, водитель выбрался.",
		"Инцидент на Щелкунчике обошёлся без гибели.",
		"Фонд собирает деньги на лечение онкологии.",
		"Путин заявил о безработице в России.",
		"Минздрав изменил правила больничных.",
		"Цены на авто выросли.",
	}
	for _, text := range allowed {
		assert.False(t, IsTragedy(text), text)
	}
}

func TestSkipReply(t *testing.T) {
	assert.True(t, skipReply("SKIP"))
	assert.True(t, skipReply(" skip "))
	assert.False(t, skipReply(`{"text":"Цены выросли"}`))
}

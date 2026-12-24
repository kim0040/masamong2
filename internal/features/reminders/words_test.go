package reminders

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/lang"
)

// said is one everyday way of saying when, on Monday 2026-09-28 at 10:00: the times it may mean (month-day clock,
// soonest first), what is left to remind, and the repetition ("" for none).
type said struct{ text, when, rest, repeat string }

var everyday = map[string][]said{
	"ko": {
		// so long from now
		{"한 시간 뒤에 빨래", "09-28 11:00", "빨래", ""},
		{"1시간 30분 뒤 회의", "09-28 11:30", "회의", ""},
		{"1시간 반 뒤 회의", "09-28 11:30", "회의", ""},
		{"한 시간 반 뒤", "09-28 11:30", "", ""},
		{"반 시간 뒤", "09-28 10:30", "", ""},
		{"지금부터 10분만 있다가 라면", "09-28 10:10", "라면", ""},
		{"사흘 뒤", "10-01 10:00", "", ""},
		{"이틀 뒤 9시 병원", "09-30 09:00 | 09-30 21:00", "병원", ""},
		{"일주일 뒤 회의", "10-05 10:00", "회의", ""},
		{"한 달 뒤 구독 해지", "10-28 10:00", "구독 해지", ""},
		// the clock
		{"세 시에 회의", "09-28 15:00 | 09-29 03:00", "회의", ""},
		{"내일 아침 일곱 시 반 수영", "09-29 07:30", "수영", ""},
		{"3시 10분 전 전화", "09-28 14:50 | 09-29 02:50", "전화", ""},
		{"3시 10분 전화하기", "09-28 15:10 | 09-29 03:10", "전화하기", ""},
		{"3시 반찬 가게", "09-28 15:00 | 09-29 03:00", "반찬 가게", ""},
		{"두 시간짜리 영화 7시", "09-28 19:00 | 09-29 07:00", "두 시간짜리 영화", ""},
		{"3시 회의 10분 전에 알려줘", "09-28 14:50 | 09-29 02:50", "회의", ""},
		{"1시간 전에 시작한 빨래 3시에 꺼내기", "09-28 15:00 | 09-29 03:00", "1시간 전에 시작한 빨래 꺼내기", ""},
		// the half of the day
		{"밤 12시 티켓팅", "09-29 00:00", "티켓팅", ""},
		{"밤 1시 게임", "09-29 01:00", "게임", ""},
		{"낮 12시 밥", "09-28 12:00", "밥", ""},
		{"점심 1시 약속", "09-28 13:00", "약속", ""},
		{"오늘 새벽 4시 축구", "09-29 04:00", "축구", ""},
		{"내일 새벽 2시 경기", "09-29 02:00", "경기", ""},
		{"오늘 자정", "09-29 00:00", "", ""},
		{"내일 이맘때", "09-29 10:00", "", ""},
		// the day
		{"내일 모레 9시 병원", "09-30 09:00 | 09-30 21:00", "병원", ""},
		{"다다음주 월요일 오후 3시", "10-12 15:00", "", ""},
		{"다음 달 30일", "10-30 09:00", "", ""},
		{"이번 달 말일", "09-30 09:00", "", ""},
		{"내년 12월 25일 선물", "2027-12-25 09:00", "선물", ""},
		{"2027년 1월 5일 오전 9시", "2027-01-05 09:00", "", ""},
		{"주말에 청소", "10-03 09:00", "청소", ""},
		{"월요일 회의 자료 내일 오후 3시에 보내기", "09-29 15:00", "월요일 회의 자료 보내기", ""},
		{"오늘 할 일 내일 오전 9시에 정리", "09-29 09:00", "오늘 할 일 정리", ""},
		{"금요일(10/2) 오후 3시 발표", "10-02 15:00", "발표", ""},
		{"월요일 9시 회의", "09-28 21:00 | 10-05 09:00", "회의", ""},
		{"토요일부터 일요일까지 여행", "10-03 09:00", "일요일까지 여행", ""},
		// again and again
		{"매일 오전 9시 스트레칭", "09-29 09:00", "스트레칭", "daily"},
		{"매일 물 마시기", "09-29 09:00", "물 마시기", "daily"},
		{"매일 9시 약", "09-28 21:00 | 09-29 09:00", "약", "daily"},
		{"매일 이 시간에 알려줘 물", "09-29 10:00", "물", "daily"},
		{"아침마다 물", "09-29 08:00", "물", "daily"},
		{"내일부터 매일 오전 9시 약", "09-29 09:00", "약", "daily"},
		{"오늘부터 매일 9시 약", "09-28 21:00 | 09-29 09:00", "약", "daily"},
		{"12월 31일까지 매일 오전 9시 운동", "09-29 09:00", "운동", "daily until 2026-12-31"},
		{"3일 동안 매일 오전 9시 약", "09-29 09:00", "약", "daily until 2026-10-01"},
		{"평일 아침 7시 기상", "09-29 07:00", "기상", "weekly 1 2 3 4 5"},
		{"주말마다 오전 10시 청소", "10-03 10:00", "청소", "weekly 0 6"},
		{"매주 월요일 오전 11시 회의", "09-28 11:00", "회의", "weekly 1"},
		{"매주 월요일 오전 10시 회의 10분 전에 알려줘", "10-05 09:50", "회의", "weekly 1"},
		{"매주 월수금 저녁 7시 운동", "09-28 19:00", "운동", "weekly 1 3 5"},
		{"매주 화, 목 저녁 7시 필라테스", "09-29 19:00", "필라테스", "weekly 2 4"},
		{"매주 월~금 오전 8시 출근", "09-29 08:00", "출근", "weekly 1 2 3 4 5"},
		{"월~금 오전 8시 출근", "09-29 08:00", "출근", "weekly 1 2 3 4 5"},
		{"월수금 저녁 7시 운동", "09-28 19:00", "운동", "weekly 1 3 5"},
		{"일요일마다 교회 가기 오전 10시", "10-04 10:00", "교회 가기", "weekly 0"},
		{"매주 토론 모임 저녁 9시", "09-28 21:00", "토론 모임", "weekly"},
		{"화, 목 저녁 7시 필라테스", "09-29 19:00", "필라테스", "weekly 2 4"},
		{"금일 오후 3시 회의", "09-28 15:00", "회의", ""},
		{"수금 오후 3시", "09-28 15:00", "수금", ""},
		{"토목 수업 오후 3시", "09-28 15:00", "토목 수업", ""},
		{"매달 25일 월급", "10-25 09:00", "월급", "monthly 25"},
		{"매달 말일 카드값", "09-30 09:00", "카드값", "monthly 31"},
		{"2시간마다 물 마시기", "09-28 12:00", "물 마시기", "hours 2"},
		{"격일로 오전 9시 운동", "09-29 09:00", "운동", "hours 48"},
		{"3일마다 물 주기", "09-29 09:00", "물 주기", "other"},
		{"매일경제 구독 내일 오후 3시", "09-29 15:00", "매일경제 구독", ""},
		// several times and days in one text
		{"7시 영화 예매 9시에 알려줘", "09-28 21:00 | 09-29 09:00", "7시 영화 예매", ""},
		{"3시 회의 2시 50분에 알려줘", "09-28 14:50 | 09-29 02:50", "3시 회의", ""},
		{"매주 월요일 11시 금요일 발표 준비", "09-28 11:00 | 09-28 23:00", "금요일 발표 준비", "weekly 1"},
		{"매일 밤 11시 내일 준비물 챙기기", "09-28 23:00", "내일 준비물 챙기기", "daily"},
		{"매일 9시 오늘 할 일 정리", "09-28 21:00 | 09-29 09:00", "오늘 할 일 정리", "daily"},
		{"매일 9시 10월 5일 시험 공부", "09-28 21:00 | 09-29 09:00", "10월 5일 시험 공부", "daily"},
		{"매주 금요일 6시 다음 주 식단 짜기", "10-02 06:00 | 10-02 18:00", "다음 주 식단 짜기", "weekly 5"},
		{"9시에 다음 주 식단 짜기", "09-28 21:00 | 09-29 09:00", "다음 주 식단 짜기", ""},
		{"매주 월요일 회의 자료 내일 3시에 보내기", "09-29 03:00 | 09-29 15:00", "매주 월요일 회의 자료 보내기", ""},
		{"내일 3시 매일 먹는 약 사기", "09-29 03:00 | 09-29 15:00", "매일 먹는 약 사기", ""},
		{"매일 먹는 약 내일 3시에 사기", "09-29 03:00 | 09-29 15:00", "매일 먹는 약 사기", ""},
		{"내일 3시 매일 먹는 약 자주 가는 약국에서 사기", "09-29 03:00 | 09-29 15:00", "매일 먹는 약 자주 가는 약국에서 사기", ""},
		{"내일 9시~10시 회의", "09-29 09:00 | 09-29 21:00", "9시~10시 회의", ""},
		{"내일 오전 9~10시 회의", "09-29 09:00", "오전 9~10시 회의", ""},
		{"내일 9시부터 10시까지 회의", "09-29 09:00 | 09-29 21:00", "9시부터 10시까지 회의", ""},
		{"내일 오전 9시~오후 6시 근무", "09-29 09:00", "오전 9시~오후 6시 근무", ""},
		{"내일 9시부터 오후 6시까지 근무", "09-29 09:00 | 09-29 21:00", "9시부터 오후 6시까지 근무", ""},
		{"내일 9~18시 근무", "09-29 09:00", "9~18시 근무", ""},
		{"2~3시간 뒤 전화", "09-28 13:00", "전화", ""},
		{"밤 10시 점심 도시락 싸기", "09-28 22:00", "점심 도시락 싸기", ""},
		// where a repetition begins
		{"내일 8시부터 매일 약", "09-29 08:00 | 09-29 20:00", "약", "daily"},
		{"내일 아침 8시부터 매일 약", "09-29 08:00", "약", "daily"},
		{"약 먹기 내일 8시부터 매일", "09-29 08:00 | 09-29 20:00", "약 먹기", "daily"},
		{"내일 8시 매일 약 먹기", "09-29 08:00 | 09-29 20:00", "약 먹기", "daily"},
		{"수요일부터 매일 9시 약", "09-30 09:00 | 09-30 21:00", "약", "daily"},
		{"3일 뒤부터 매일 오전 9시 약", "10-01 09:00", "약", "daily"},
		{"10월 5일부터 매주 월요일 7시 수업", "10-05 07:00 | 10-05 19:00", "수업", "weekly 1"},
		{"다음 주부터 매일 오전 9시 운동", "10-05 09:00", "운동", "daily"},
		{"다음 달부터 매달 1일 오전 9시 월세", "10-01 09:00", "월세", "monthly 1"},
		{"다음 주 월수금 7시 운동", "10-05 07:00 | 10-05 19:00", "운동", "weekly 1 3 5 until 2026-10-11"},
		{"이번 달 매일 오전 9시 약", "09-29 09:00", "약", "daily until 2026-09-30"},
		{"내일 정오부터 매일 물", "09-29 12:00", "물", "daily"},
		{"내년부터 매주 월요일 오전 9시 회의", "2027-01-04 09:00", "회의", "weekly 1"},
		{"매달 25일 금요일 모임 준비 9시", "10-25 09:00 | 10-25 21:00", "금요일 모임 준비", "monthly 25"},
		{"일주일에 한 번 월요일 9시 청소", "09-28 21:00 | 10-05 09:00", "청소", "weekly"},
		{"한 달에 한 번 5일 9시 정산", "10-05 09:00 | 10-05 21:00", "정산", "monthly 5"},
		// a weekday of a month
		{"다음 달 첫째 월요일 9시 회의", "10-05 09:00 | 10-05 21:00", "회의", ""},
		{"다음 달 마지막 주 금요일 오후 6시 회식", "10-30 18:00", "회식", ""},
		{"10월 둘째 주 화요일 오전 9시 검진", "10-13 09:00", "검진", ""},
		{"셋째 주 금요일 오후 3시 회의", "10-16 15:00", "회의", ""},
		// a word of the time that is part of another one
		{"7시 저녁 약속", "09-28 19:00", "저녁 약속", ""},
		{"저녁 7:00 약속", "09-28 19:00", "약속", ""},
		{"내일 저녁밥 사기", "09-29 18:00", "저녁밥 사기", ""},
		{"내일 저녁에 장보기", "09-29 18:00", "장보기", ""},
		// written with no question left
		{"07:30 기상", "09-29 07:30", "기상", ""},
		{"2026-10-05 10:00 발표", "10-05 10:00", "발표", ""},
		// another language on a Korean server
		{"tomorrow at 15:30 call", "09-29 15:30", "call", ""},
		{"3pm tomorrow call", "09-29 15:00", "call", ""},
		{"every day at 9am stretch", "09-29 09:00", "stretch", "daily"},
	},
	"en": {
		{"in an hour laundry", "09-28 11:00", "laundry", ""},
		{"in 1 hour 30 minutes", "09-28 11:30", "", ""},
		{"in an hour and a half call", "09-28 11:30", "call", ""},
		{"in half an hour", "09-28 10:30", "", ""},
		{"in a couple of hours", "09-28 12:00", "", ""},
		{"in 2 days at 9am", "09-30 09:00", "", ""},
		{"in 2 months", "11-28 10:00", "", ""},
		{"half past 3", "09-28 15:30 | 09-29 03:30", "", ""},
		{"quarter to 5 call", "09-28 16:45 | 09-29 04:45", "call", ""},
		{"at three o'clock call", "09-28 15:00 | 09-29 03:00", "call", ""},
		{"12 at night", "09-29 00:00", "", ""},
		{"tonight at 1", "09-29 01:00", "", ""},
		{"remind me 10 minutes before my 3pm meeting", "09-28 14:50", "meeting", ""},
		{"day after tomorrow at 3pm", "09-30 15:00", "", ""},
		{"friday next week at 3pm demo", "10-09 15:00", "demo", ""},
		{"next month on the 5th at 9am card", "10-05 09:00", "card", ""},
		{"the 30th next month", "10-30 09:00", "", ""},
		{"end of the month report", "09-30 09:00", "report", ""},
		{"this time tomorrow", "09-29 10:00", "", ""},
		{"January 5 2027 at 9am", "2027-01-05 09:00", "", ""},
		{"fri 9am dentist", "10-02 09:00", "dentist", ""},
		{"buy sun cream tomorrow", "09-29 09:00", "buy sun cream", ""},
		{"lunch at noon on friday", "10-02 12:00", "lunch", ""},
		{"every day at 9am stretch", "09-29 09:00", "stretch", "daily"},
		{"every morning at 7 vitamins", "09-29 07:00", "vitamins", "daily"},
		{"every weekday at 8am standup", "09-29 08:00", "standup", "weekly 1 2 3 4 5"},
		{"every mon, wed and fri at 6pm gym", "09-28 18:00", "gym", "weekly 1 3 5"},
		{"mondays and thursdays at 7pm class", "09-28 19:00", "class", "weekly 1 4"},
		{"monday to friday at 8am bus", "09-29 08:00", "bus", "weekly 1 2 3 4 5"},
		{"mon wed fri 7pm gym", "09-28 19:00", "gym", "weekly 1 3 5"},
		{"every month on the 25th pay rent", "10-25 09:00", "pay rent", "monthly 25"},
		{"the last day of every month invoice", "09-30 09:00", "invoice", "monthly 31"},
		{"every 2 hours drink water", "09-28 12:00", "drink water", "hours 2"},
		{"every other day at 9am plants", "09-29 09:00", "plants", "hours 48"},
		{"every other friday at 5pm drinks", "10-02 17:00", "drinks", "other"},
		{"every day until friday at 9am pill", "09-29 09:00", "pill", "daily until 2026-10-02"},
		{"weekly report tomorrow at 9am", "09-29 09:00", "weekly report", ""},
		{"remind me tomorrow at 9 to call the 7 o'clock shop", "09-29 09:00 | 09-29 21:00", "call the 7 o'clock shop", ""},
		{"3pm meeting remind me at 2:50pm", "09-28 14:50", "3pm meeting", ""},
		{"the week after next on monday at 9am review", "10-12 09:00", "review", ""},
		{"tonight at 2:30am flight", "09-29 02:30", "flight", ""},
		{"midnight tonight backup", "09-29 00:00", "backup", ""},
		{"tonight lunch prep", "09-28 21:00", "lunch prep", ""},
		{"this evening call mom", "09-28 18:00", "call mom", ""},
		{"this afternoon at 3 call", "09-28 15:00", "call", ""},
		{"meeting tomorrow 3-4pm", "09-29 15:00", "meeting 3-4pm", ""},
		{"every day at 9am prepare for tomorrow", "09-29 09:00", "prepare for tomorrow", "daily"},
		{"every monday at 11am prepare the friday report", "09-28 11:00", "prepare the friday report", "weekly 1"},
		{"every evening read the next chapter", "09-28 18:00", "read the next chapter", "daily"},
		{"from 9am tomorrow every day pill", "09-29 09:00", "pill", "daily"},
		{"every weekday starting next month at 8am bus", "10-01 08:00", "bus", "weekly 1 2 3 4 5"},
		{"mon-fri 9:00-18:00 work", "09-29 09:00", "9:00-18:00 work", "weekly 1 2 3 4 5"},
		{"in the morning call mom", "09-29 08:00", "call mom", ""},
		{"room 9a tomorrow 10am meeting", "09-29 10:00", "room 9a meeting", ""},
		{"tomorrow room 9a 10am meeting", "09-29 10:00", "room 9a meeting", ""},
		{"call at 9 about next week", "09-28 21:00 | 09-29 09:00", "call next week", ""},
		{"every day at 9am starting friday pill", "10-02 09:00", "pill", "daily"},
		{"starting next week every day at 9am run", "10-05 09:00", "run", "daily"},
		{"tomorrow at 8pm take pills every day", "09-29 20:00", "take pills", "daily"},
		{"tomorrow at 3pm buy the every day cream", "09-29 15:00", "buy the every day cream", ""},
		{"the last friday of the month at 5pm drinks", "10-30 17:00", "drinks", ""},
		{"the first monday of november at 9am report", "11-02 09:00", "report", ""},
	},
	"ja": {
		{"一時間後に洗濯", "09-28 11:00", "洗濯", ""},
		{"1時間半後", "09-28 11:30", "", ""},
		{"1時間30分後", "09-28 11:30", "", ""},
		{"三時に電話", "09-28 15:00 | 09-29 03:00", "電話", ""},
		{"午後三時半に会議", "09-28 15:30", "会議", ""},
		{"夜12時にチケット", "09-29 00:00", "チケット", ""},
		{"昼の1時に約束", "09-28 13:00", "約束", ""},
		{"正午に薬", "09-28 12:00", "薬", ""},
		{"3時の会議の10分前に教えて", "09-28 14:50 | 09-29 02:50", "会議", ""},
		{"明晩8時に映画", "09-29 20:00", "映画", ""},
		{"再来週の水曜 午後3時", "10-14 15:00", "", ""},
		{"来月5日", "10-05 09:00", "", ""},
		{"週末に掃除", "10-03 09:00", "掃除", ""},
		{"5時に三点セット", "09-28 17:00 | 09-29 05:00", "三点セット", ""},
		{"毎朝7時に薬", "09-29 07:00", "薬", "daily"},
		{"毎日午前9時に日記", "09-29 09:00", "日記", "daily"},
		{"平日の朝8時に出勤", "09-29 08:00", "出勤", "weekly 1 2 3 4 5"},
		{"毎週月水金の19時にジム", "09-28 19:00", "ジム", "weekly 1 3 5"},
		{"月曜から金曜まで午前8時に出勤", "09-29 08:00", "出勤", "weekly 1 2 3 4 5"},
		{"土日の午前10時に掃除", "10-03 10:00", "掃除", "weekly 0 6"},
		{"毎月25日に家賃", "10-25 09:00", "家賃", "monthly 25"},
		{"毎月末に請求書", "09-30 09:00", "請求書", "monthly 31"},
		{"2時間ごとに水", "09-28 12:00", "水", "hours 2"},
		{"毎日新聞を明日午後3時に買う", "09-29 15:00", "毎日新聞 買う", ""},
		{"夜の9時に電話", "09-28 21:00", "電話", ""},
		{"今夜2時に試合", "09-29 02:00", "試合", ""},
		{"今日の正午に昼食", "09-28 12:00", "昼食", ""},
		{"明日昼食の予約", "09-29 12:00", "昼食の予約", ""},
		{"明日の朝ごはんを買う", "09-29 08:00", "朝ごはんを買う", ""},
		{"第2金曜日の夜8時に飲み会", "10-09 20:00", "飲み会", ""},
		{"3時の会議 2時50分に教えて", "09-28 14:50 | 09-29 02:50", "3時の会議", ""},
		{"明日9時から10時まで会議", "09-29 09:00 | 09-29 21:00", "9時から10時まで会議", ""},
		{"来月最初の月曜日9時に会議", "10-05 09:00 | 10-05 21:00", "会議", ""},
		{"明日から毎日9時に薬", "09-29 09:00 | 09-29 21:00", "薬", "daily"},
		{"来週から毎日9時に運動", "10-05 09:00 | 10-05 21:00", "運動", "daily"},
		{"毎日9時に明日の準備", "09-28 21:00 | 09-29 09:00", "明日の準備", "daily"},
		{"明日3時に毎日の薬を買う", "09-29 03:00 | 09-29 15:00", "毎日の薬を買う", ""},
	},
	"es": {
		{"en una hora lavar", "09-28 11:00", "lavar", ""},
		{"en media hora", "09-28 10:30", "", ""},
		{"en una hora y media llamar", "09-28 11:30", "llamar", ""},
		{"dentro de una semana", "10-05 10:00", "", ""},
		{"a las tres", "09-28 15:00 | 09-29 03:00", "", ""},
		{"a las 9 y media de la mañana correr", "09-29 09:30", "correr", ""},
		{"a las 3 menos cuarto", "09-28 14:45 | 09-29 02:45", "", ""},
		{"a las 12 de la noche", "09-29 00:00", "", ""},
		{"10 minutos antes de la reunión de las 3 de la tarde", "09-28 14:50", "reunión", ""},
		{"mañana a las 7 de la mañana", "09-29 07:00", "", ""},
		{"el lunes que viene a las 9 de la mañana", "10-05 09:00", "", ""},
		{"el 5 del mes que viene", "10-05 09:00", "", ""},
		{"este fin de semana limpiar", "10-03 09:00", "limpiar", ""},
		{"cada mañana a las 7 vitaminas", "09-29 07:00", "vitaminas", "daily"},
		{"todos los días a las 9 de la mañana estirar", "09-29 09:00", "estirar", "daily"},
		{"todos los lunes y miércoles a las 7 de la tarde gimnasio", "09-28 19:00", "gimnasio", "weekly 1 3"},
		{"de lunes a viernes a las 8 de la mañana autobús", "09-29 08:00", "autobús", "weekly 1 2 3 4 5"},
		{"lunes y miércoles a las 7 de la tarde gimnasio", "09-28 19:00", "gimnasio", "weekly 1 3"},
		{"cada mes el 25 alquiler", "10-25 09:00", "alquiler", "monthly 25"},
		{"cada 2 horas agua", "09-28 12:00", "agua", "hours 2"},
		{"cada 3 días regar", "09-29 09:00", "regar", "other"},
		{"mañana a las 9 llamar a la tienda de las 7", "09-29 09:00 | 09-29 21:00", "llamar a la tienda de las 7", ""},
		{"esta noche a las 2 partido", "09-29 02:00", "partido", ""},
		{"la semana que viene el lunes a las 9 reunión", "10-05 09:00 | 10-05 21:00", "reunión", ""},
		{"el primer lunes del mes a las 9 informe", "10-05 09:00 | 10-05 21:00", "informe", ""},
		{"cada día a las 21:00 preparar lo de mañana", "09-28 21:00", "preparar lo de mañana", "daily"},
		{"a partir de mañana cada día a las 8:30 pastilla", "09-29 08:30 | 09-29 20:30", "pastilla", "daily"},
	},
	"zh-Hans": {
		{"一小时后洗衣服", "09-28 11:00", "洗衣服", ""},
		{"半小时后", "09-28 10:30", "", ""},
		{"一个半小时后", "09-28 11:30", "", ""},
		{"三点开会", "09-28 15:00 | 09-29 03:00", "开会", ""},
		{"下午三点一刻开会", "09-28 15:15", "开会", ""},
		{"晚上12点抢票", "09-29 00:00", "抢票", ""},
		{"中午1点见面", "09-28 13:00", "见面", ""},
		{"今天凌晨4点看球", "09-29 04:00", "看球", ""},
		{"下午3点开会前10分钟提醒我", "09-28 14:50", "开会", ""},
		{"快一点下午3点出发", "09-28 15:00", "快一点 出发", ""},
		{"明晚8点看电影", "09-29 20:00", "看电影", ""},
		{"下下周三", "10-14 09:00", "", ""},
		{"下个月5号", "10-05 09:00", "", ""},
		{"周末打扫", "10-03 09:00", "打扫", ""},
		{"每天早上7点吃药", "09-29 07:00", "吃药", "daily"},
		{"每晚10点锁门", "09-28 22:00", "锁门", "daily"},
		{"到12月31日每天早上9点跑步", "09-29 09:00", "跑步", "daily until 2026-12-31"},
		{"工作日早上8点上班", "09-29 08:00", "上班", "weekly 1 2 3 4 5"},
		{"每周一三五晚上7点健身", "09-28 19:00", "健身", "weekly 1 3 5"},
		{"周一至周五早上8点上班", "09-29 08:00", "上班", "weekly 1 2 3 4 5"},
		{"周六周日早上10点打扫", "10-03 10:00", "打扫", "weekly 0 6"},
		{"每周一三点开会", "09-28 15:00 | 10-05 03:00", "开会", "weekly 1"},
		{"周二三点开会", "09-29 03:00 | 09-29 15:00", "开会", ""},
		{"每月25号交房租", "10-25 09:00", "交房租", "monthly 25"},
		{"每2小时喝水", "09-28 12:00", "喝水", "hours 2"},
		{"今晚2点看球", "09-29 02:00", "看球", ""},
		{"8点早餐", "09-29 08:00", "早餐", ""},
		{"明天晚饭7点", "09-29 19:00", "晚饭", ""},
		{"7点的电影 6点提醒我", "09-28 18:00 | 09-29 06:00", "7点的电影", ""},
		{"明天9点到10点开会", "09-29 09:00 | 09-29 21:00", "9点到10点开会", ""},
		{"下个月第一个星期一9点开会", "10-05 09:00 | 10-05 21:00", "开会", ""},
		{"每天下午3点吃药", "09-28 15:00", "吃药", "daily"},
		{"从明天开始每天9点吃药", "09-29 09:00 | 09-29 21:00", "吃药", "daily"},
		{"下周开始每天9点跑步", "10-05 09:00 | 10-05 21:00", "跑步", "daily"},
		{"明天3点买每天吃的药", "09-29 03:00 | 09-29 15:00", "买每天吃的药", ""},
	},
}

var kst = time.FixedZone("KST", 9*60*60)

func (p *Repeat) String() string {
	if p == nil {
		return ""
	}
	out := p.Kind
	for _, d := range p.Weekdays {
		out += fmt.Sprintf(" %d", d)
	}
	for _, n := range []int{p.Day, p.Every} {
		if n != 0 {
			out += fmt.Sprintf(" %d", n)
		}
	}
	if !p.Until.IsZero() {
		out += " until " + p.Until.Format(time.DateOnly)
	}
	return out
}

func TestEverydayWordsForATime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, kst)
	for _, tag := range lang.Available() {
		words, _ := lang.Get(tag)
		if len(everyday[tag]) == 0 {
			t.Errorf("no everyday words for %s", tag)
		}
		for _, c := range everyday[tag] {
			w, err := Parse(c.text, now, kst, words.Time, Options{DefaultTime: "09:00"})
			var when []string
			for _, at := range w.Candidates {
				layout := "01-02 15:04"
				if at.At.Year() != now.Year() {
					layout = "2006-01-02 15:04"
				}
				when = append(when, at.At.Format(layout))
			}
			if got := (said{c.text, strings.Join(when, " | "), w.Rest, w.Repeat.String()}); err != nil || got != c {
				t.Errorf("%s:\n got %+v (%v)\nwant %+v", tag, got, err, c)
			}
		}
	}
}

// Words that say no time, or a time that is over, must not turn into some moment.
func TestWordsThatAreNoTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, kst)
	for tag, list := range map[string][]string{
		"ko":      {"두 시간짜리 영화", "3번 말했잖아", "퇴근 10분 전에 알려줘", "다음 주", "금요", "한시라도 빨리", "다음 달에 여권 갱신", "30초 뒤", "내일 25시 회의", "매일 25:00 약"},
		"en":      {"sat to sun trip", "one more time", "ten people came", "in a hurry", "the weekly report", "daily standup", "tomorrow at 25:00", "at 9:75 call"},
		"ja":      {"一時停止", "一分咲き", "毎日新聞"},
		"es":      {"las tres amigas", "una media naranja", "el mar"},
		"zh-Hans": {"快一点", "一分钱一分货"},
	} {
		words, _ := lang.Get(tag)
		for _, text := range list {
			if w, err := Parse(text, now, kst, words.Time, Options{DefaultTime: "09:00"}); !errors.Is(err, ErrNoTime) {
				t.Errorf("%s: %q = %+v, %v", tag, text, w, err)
			}
		}
	}
	ko, _ := lang.Get("ko") // the others are read on a Korean server too
	for text, want := range map[string]error{"오늘 오전 9시": ErrPast, "어제 3시": ErrPast, "2월 30일": ErrInvalidDate, "내년 2월 30일": ErrInvalidDate,
		"이번 달 마지막 금요일 9시 회식": ErrPast, "this morning at 9 call": ErrPast, "esta mañana a las 9 llamar": ErrPast, "这个月最后一个星期五9点聚餐": ErrPast,
		"다음 주 9시 회의": ErrWhichDay, "다음 달 9시 회의": ErrWhichDay, "회의 9시 다음 주": ErrWhichDay, "다음 주 저녁 7시 회식": ErrWhichDay, "다음 주 점심 약속": ErrWhichDay,
		"다음 달에 여권 갱신": ErrWhichDay, "내년 3시 회의": ErrWhichDay, "last friday at 3pm": ErrPast, "9시 회의 다음 주에 알려줘": ErrWhichDay, "remind me next week to call at 9": ErrWhichDay, "next week at 9 dentist": ErrWhichDay, "next month at 9": ErrWhichDay, "dentist at 9 next week": ErrWhichDay,
		"来週9時に会議": ErrWhichDay, "来週9:00に会議": ErrWhichDay, "la próxima semana a las 9": ErrWhichDay, "下周9点开会": ErrWhichDay} {
		if w, err := Parse(text, now, kst, ko.Time, Options{}); !errors.Is(err, want) {
			t.Errorf("%q = %+v, %v; want %v", text, w, err, want)
		}
	}
}

// A repetition there is no rule for must be recognised, so that it can be refused: it is no single moment, and no
// repetition of another kind.
func TestRepetitionsWithoutARule(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, kst)
	for tag, list := range map[string][]string{
		"ko": {"매달 마지막 금요일 오전 9시에 회식", "매달 셋째 주 금요일 9시 회식", "매월 첫째 월요일 9시 보고", "매달 금요일 9시 모임", "15분마다 스트레칭", "격주 금요일 9시 회의", "한 달에 두 번 9시 청소",
			"하루에 두 번 9시 약", "하루 3번 약", "일주일에 세 번 운동", "매일 아침 저녁 약", "아침저녁으로 약", "3일마다 물 주기", "분기마다 보고서", "매년 10월 5일 생일", "매일 7시, 19시 약", "매일 아침 9시 저녁 7시 약"},
		"en": {"every fifteen minutes stretch", "every half hour water", "every other weekend at 9 clean", "every second monday at 9 sync", "every two weeks at 9 clean", "twice a day pill",
			"three times a week gym", "every morning and evening pill", "every quarter report", "the last friday of every month at 5pm drinks", "every first monday of the month at 9 report",
			"every month on friday at 5pm drinks", "the second tuesday of each month at 9 class"},
		"ja": {"毎月最終金曜日9時に会議", "毎月第2火曜日9時に会議", "15分ごとに休憩", "一日三回薬", "毎日朝晩薬", "隔週金曜9時に会議", "四半期ごとに報告"},
		"es": {"el último viernes de cada mes a las 9 cena", "cada primer lunes del mes a las 9 informe", "tres veces al día pastilla", "cada quince minutos estirar", "cada media hora agua",
			"mañana y noche pastilla", "cada trimestre informe"},
		"zh-Hans": {"每个月最后一个星期五9点聚餐", "每月第二个星期二9点开会", "每15分钟休息", "一天两次吃药", "每天三次吃药", "早晚各一次吃药", "每半个小时喝水", "每个季度报告"},
	} {
		words, _ := lang.Get(tag)
		for _, text := range list {
			if w, err := Parse(text, now, kst, words.Time, Options{DefaultTime: "09:00"}); err != nil || w.Repeat == nil || w.Repeat.Kind != RepeatOther {
				t.Errorf("%s: %q = %+v %v, %v", tag, text, w, w.Repeat, err)
			}
		}
	}
}

// The time of day is looked for in what to remind before the usual one stands in.
func TestTheTimeOfDayMayStandWithWhatToRemind(t *testing.T) {
	t.Parallel()
	ko, _ := lang.Get("ko")
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, kst)
	for _, c := range []struct{ when, what, want string }{
		{"매일", "오전 10시 스트레칭", "09-29 10:00"},
		{"내일", "9시 회의", "09-29 09:00 | 09-29 21:00"},
		{"내일", "저녁 7시 회식", "09-29 19:00"},
		{"내일", "오후 3시 회의 10분 전", "09-29 14:50"},
		{"내일", "저녁 약속", "09-29 18:00"},
		{"내일", "call at 3pm", "09-29 15:00"},
		{"내일", "빨래", "09-29 09:00"},
		{"내일 아침", "3시 회의 준비", "09-29 08:00"},
		{"내일 아침", "9시 회의", "09-29 09:00"},
		{"매일 저녁", "7시 스트레칭", "09-28 19:00"},
		{"내일 7시", "3시 회의 준비", "09-29 07:00 | 09-29 19:00"},
	} {
		w, err := Parse(c.when, now, kst, ko.Time, Options{DefaultTime: "09:00", Then: c.what})
		var got []string
		for _, at := range w.Candidates {
			got = append(got, at.At.Format("01-02 15:04"))
		}
		if err != nil || strings.Join(got, " | ") != c.want {
			t.Errorf("%q and %q = %v, %v; want %s", c.when, c.what, got, err, c.want)
		}
	}
}

// A repetition that is not wanted (Options.Once) leaves its words alone.
func TestOnceReadsNoRepetition(t *testing.T) {
	t.Parallel()
	ko, _ := lang.Get("ko")
	w, err := Parse("내일 매일 하는 운동 오후 3시", time.Date(2026, 9, 28, 10, 0, 0, 0, kst), kst, ko.Time, Options{Once: true})
	if err != nil || w.Repeat != nil || w.Rest != "매일 하는 운동" || w.Candidates[0].At.Format("01-02 15:04") != "09-29 15:00" {
		t.Fatalf("%+v, %v", w, err)
	}
}

// A pattern that does not compile would silently read nothing.
func TestTheTimeWordsOfEveryPackWork(t *testing.T) {
	t.Parallel()
	groups := map[string]bool{"": true, "pre": true, "post": true, "h": true, "m": true, "m2": true, "half": true, "half2": true, "before": true,
		"ampm": true, "mo": true, "mon": true, "d": true, "y": true, "n": true, "unit": true, "sum": true, "days": true,
		"am": true, "noon": true, "pm": true, "night": true}
	units := []string{"minute", "hour", "day", "week", "month", "year"}
	for _, tag := range lang.Available() {
		p, _ := lang.Get(tag)
		w := p.Time
		patterns := slices.Concat(w.Hours, w.Dates, w.DayOfMonth, w.After, w.Before, w.Amounts, w.MonthEnd, w.During, w.NthMonth, w.RepeatOf, w.HourOf, w.Again)
		for kind, list := range w.Repeat {
			if !slices.Contains(repeatKinds, kind) {
				t.Errorf("%s: unknown kind of repetition %q", tag, kind)
			}
			patterns = append(patterns, list...)
		}
		for _, kind := range repeatKinds {
			if len(w.Repeat[kind]) == 0 {
				t.Errorf("%s has no words for the repetition %q", tag, kind)
			}
		}
		for _, expr := range patterns {
			r, err := regexp.Compile(expr)
			if err != nil {
				t.Errorf("%s: %v", tag, err)
				continue
			}
			for _, g := range r.SubexpNames() {
				if !groups[g] {
					t.Errorf("%s: unknown group %q in %s", tag, g, expr)
				}
			}
		}
		for word, unit := range w.Units {
			if _, one, ok := strings.Cut(unit, " "); ok {
				unit = one
			}
			if !slices.Contains(units, unit) {
				t.Errorf("%s: %q is an unknown unit %q", tag, word, unit)
			}
		}
		for word, v := range w.DayParts {
			if _, _, ok := ParseClock(v); !ok {
				t.Errorf("%s: %q is no clock time for %q", tag, v, word)
			}
		}
	}
}

// Whatever the words, the times are to come and in order, and nothing breaks on odd mixtures.
func TestAnyMixtureOfWords(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	var pieces []string
	for _, tag := range lang.Available() {
		for _, c := range everyday[tag] {
			pieces = append(pieces, strings.Fields(c.text)...)
		}
	}
	raw, err := os.ReadFile("testdata/sentences.tsv")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		pieces = append(pieces, strings.Fields(strings.Split(line, "\t")[1])...)
	}
	pieces = append(pieces, "\x00", "İ", "ẞ", "99시", "0시", "24시", "2월 30일", "0일", "1000000일 뒤", "99999999999999999999시간 뒤", "0.0001분 뒤", "🙂", "")
	words := lang.For("ko", "ko").Time
	for range 1500 {
		var b strings.Builder
		for range 1 + rng.IntN(7) {
			b.WriteString(pieces[rng.IntN(len(pieces))])
			if rng.IntN(4) > 0 {
				b.WriteByte(' ')
			}
		}
		now := time.Date(2026, time.Month(1+rng.IntN(12)), 1+rng.IntN(31), rng.IntN(24), rng.IntN(60), rng.IntN(60), 0, kst)
		w, err := Parse(b.String(), now, kst, words, Options{DefaultTime: "09:00"})
		if (err == nil) != (len(w.Candidates) > 0) {
			t.Fatalf("%q: %+v, %v", b.String(), w, err)
		}
		for i, c := range w.Candidates {
			if !c.At.After(now.Add(-time.Minute)) || i > 0 && !c.At.After(w.Candidates[i-1].At) {
				t.Fatalf("%q at %s: %+v", b.String(), now, w)
			}
		}
	}
}

func BenchmarkParseALineWithoutATime(b *testing.B) {
	words := lang.For("ko", "ko").Time
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)
	for b.Loop() {
		_, _ = Parse("어제 그 얘기 진짜 웃겼는데 우리 언제 다시 만나서 얘기하자", now, time.UTC, words, Options{})
	}
}

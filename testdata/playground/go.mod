module example.com/shop

go 1.22

require (
	example.com/rates v1.0.0
	example.com/shopplugins v0.0.0
)

replace (
	example.com/rates => ./rates
	example.com/shopplugins => ./plugins
)

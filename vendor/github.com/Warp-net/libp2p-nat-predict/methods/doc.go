// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package methods holds the NAT port prediction methods of the literature,
// one file each. A method that scores ports is built by its New function and
// used as a natpredict.Method; its state stays private. A method that is a
// measurement or a punching procedure is a set of functions over
// natpredict.Sampler and natpredict.Opener.
//
//	preservation.go  RFC 6081 §5.4, Takeda 2003 §6.4   NewPreservation, QualifyPreservation, RandomPort
//	linear.go        Takeda 2003 §7.2, §8.4            NewLinear, MeasureLinear
//	jump.go          Yao, Hwang, Yeh 2014              NewJump
//	counter.go       Klinec, Matyáš 2014               NewCounter, NewPerDestination, ExpectedOffset, BabyStepGiantStep
//	poisson.go       Huang et al. 2019                 NewPoisson, PoissonRate, EVM, PSM
//	devm.go          Keller, Hoßfeld, von Mammen 2022  TrafficRate, DEVM, DPSM, RandomTarget
//	massopen.go      Wei, Yamada, Yoshida, Goto 2008   Waves, MassOpen
//	sourceport.go    Wang et al. 2006                  ChangeSourcePort
//	lowttl.go        Wei et al. 2008, RFC 5508         LowTTLOpen, LowTTLProber
//	echotest.go      RFC 6081 §3.4, §5.5               EchoTest, EchoTestPredict
//	portblock.go     RFC 7422, Juniper, Cisco          NewPortBlock, RFC7422, Juniper, Cisco
//	birthday.go      Tailscale, EasyTier               NewBirthday, Spray, BirthdayProbability
//	independent.go   RFC 4787                          NewIndependent
package methods

// maxForeign caps the foreign allocations a counter method accepts between
// two of our mappings: a larger gap is a jump, not traffic.
const maxForeign = 4096
